//! The ts-conformance protocol (DESIGN.md 3.2) over the Ezno checker library.
//!
//! One JSON request per line on stdin, one reply per line on stdout. A query is
//! answered with the type Ezno recorded for the expression with exactly the
//! query's span, printed by Ezno's own printer; otherwise it is declined, as it
//! is when that type is Ezno's error type.

use std::collections::HashMap;
use std::io::{BufRead, Write};
use std::os::fd::FromRawFd;
use std::os::unix::process::ExitStatusExt;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::path::{Component, Path, PathBuf};
use std::process::{Command, Stdio};

use ezno_checker::context::information::ModuleInformation;
use ezno_checker::source_map::Nullable;
use ezno_checker::synthesis::EznoParser;
use ezno_checker::types::printing::print_type;
use ezno_checker::types::TypeId;
use ezno_checker::{
    check_project, ASTImplementation, SourceId, TypeCheckOptions, INTERNAL_DEFINITION_FILE_PATH,
};
use serde_json::{json, Value};

extern "C" {
    fn dup(fd: i32) -> i32;
    fn dup2(from: i32, to: i32) -> i32;
}

/// Marks the process that checks a single test.
const CHILD_FLAG: &str = "--one";
const SIGKILL: i32 = 9;

/// Files Ezno is given as entry points; the others are only readable by
/// imports.
const SOURCE_EXTENSIONS: [&str; 8] = ["ts", "tsx", "mts", "cts", "js", "jsx", "mjs", "cjs"];

/// Drops `.` and `..` segments and roots the path at `/`.
fn normalise(path: &Path) -> PathBuf {
    let mut out = PathBuf::from("/");
    for part in path.components() {
        match part {
            Component::Normal(name) => out.push(name),
            Component::ParentDir => {
                out.pop();
            }
            _ => {}
        }
    }
    out
}

fn is_source(path: &Path) -> bool {
    let extension = path.extension().and_then(|e| e.to_str());
    extension.is_some_and(|e| SOURCE_EXTENSIONS.contains(&e))
}

/// Whether Ezno's parser accepts a source file, with the options `check_project`
/// gives it.
fn parses(path: &Path, source: &str, options: &TypeCheckOptions) -> bool {
    let is_js = path.extension().and_then(|e| e.to_str()).is_some_and(|e| e.ends_with("js"));
    let parse_options = EznoParser::parse_options(
        is_js,
        options.extra_syntax,
        options.parse_comments,
        options.lsp_mode,
    );
    EznoParser::module_from_string(SourceId::NULL, source.to_owned(), parse_options, &mut ())
        .is_ok()
}

fn text<'a>(value: &'a Value, key: &str) -> &'a str {
    value[key].as_str().unwrap_or_default()
}

fn list<'a>(value: &'a Value, key: &str) -> &'a [Value] {
    value[key].as_array().map_or(&[], Vec::as_slice)
}

/// Checks one test and answers its queries. `None` when there were entry files
/// and Ezno produced no module at all, which is what a parse error in every one
/// of them leaves.
fn check(request: &Value) -> Option<Vec<Value>> {
    let mut files: HashMap<PathBuf, String> = HashMap::new();
    let mut entries = Vec::new();
    for file in list(request, "files") {
        if file["lib"].as_bool() == Some(true) {
            continue;
        }
        let path = normalise(Path::new(text(file, "name")));
        if is_source(&path) {
            entries.push(path.clone());
        }
        files.insert(path, text(file, "text").to_owned());
    }
    if let Some(links) = request["symlinks"].as_object() {
        for (link, target) in links {
            let target = normalise(Path::new(target.as_str().unwrap_or_default()));
            if let Some(content) = files.get(&target).cloned() {
                files.insert(normalise(Path::new(link)), content);
            }
        }
    }

    let options = TypeCheckOptions { store_type_mappings: true, ..TypeCheckOptions::default() };
    let had_entries = !entries.is_empty();
    // A source file the parser rejects is not shown to the checker.
    files.retain(|path, source| !is_source(path) || parses(path, source, &options));
    entries.retain(|path| files.contains_key(path));

    let read = |path: &Path| -> Option<Vec<u8>> {
        files.get(&normalise(path)).map(|t| t.as_bytes().to_vec())
    };
    let output = check_project::<_, EznoParser>(
        entries,
        vec![INTERNAL_DEFINITION_FILE_PATH.into()],
        &read,
        options,
        (),
        None,
    );
    if had_entries && output.modules.is_empty() {
        return None;
    }

    let answers = list(request, "queries").iter().map(|query| {
        let id = query["id"].clone();
        let path = normalise(Path::new(text(query, "file")));
        let module = output
            .module_contents
            .get_source_at_path(&path)
            .and_then(|source| output.modules.get(&source));
        let Some(module) = module else {
            return json!({"id": id, "type": null, "reason": "no-module"});
        };
        let offset = |key: &str| query[key].as_u64().and_then(|n| u32::try_from(n).ok());
        let instance = offset("start").zip(offset("end")).and_then(|(start, end)| {
            module.mappings.expressions_to_instances.get_exact(start..end)
        });
        let Some(instance) = instance else {
            return json!({"id": id, "type": null, "reason": "no-node"});
        };
        // The error type prints as `any`, which would be scored as an answer.
        if instance.get_value_on_ref() == TypeId::ERROR_TYPE {
            return json!({"id": id, "type": null, "reason": "error-type"});
        }
        // A panic while printing costs this answer only.
        let printed = catch_unwind(AssertUnwindSafe(|| {
            print_type(
                instance.get_value_on_ref(),
                &output.types,
                &ModuleInformation { top: &output.top_level_information, module: &module.info },
                false,
            )
        }));
        match printed {
            Ok(printed) => json!({"id": id, "type": printed}),
            Err(_) => json!({"id": id, "type": null, "reason": "print-panic"}),
        }
    });
    Some(answers.collect())
}

/// Checks the one request on stdin and writes its reply: the child process.
fn check_one() -> std::io::Result<()> {
    // The reply goes to the original stdout; anything the checker prints goes
    // to stderr, so it cannot break the protocol.
    // SAFETY: descriptors 1 and 2 are open, and the duplicate of 1 is owned by
    // `out` alone.
    let mut out = unsafe {
        let fd = dup(1);
        if fd < 0 || dup2(2, 1) < 0 {
            return Err(std::io::Error::last_os_error());
        }
        std::fs::File::from_raw_fd(fd)
    };
    let request: Value = serde_json::from_reader(std::io::stdin().lock())?;
    let test = text(&request, "test");
    let reply = match check(&request) {
        Some(results) => json!({"test": test, "status": "ok", "results": results}),
        None => json!({"test": test, "status": "parse-error", "results": []}),
    };
    serde_json::to_writer(&mut out, &reply)?;
    out.write_all(b"\n")
}

/// Every test is checked in a process of its own, as one run of Ezno's command
/// line is.
fn main() -> std::io::Result<()> {
    if std::env::args().any(|arg| arg == CHILD_FLAG) {
        return check_one();
    }
    let program = std::env::current_exe()?;
    let mut out = std::io::stdout().lock();
    for line in std::io::stdin().lock().lines() {
        let line = line?;
        let mut child = Command::new(&program)
            .arg(CHILD_FLAG)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .spawn()?;
        // Dropped after the write, which closes the pipe. A child that died
        // early is seen in its exit status.
        let _ = child.stdin.take().map(|mut pipe| pipe.write_all(line.as_bytes()));
        let output = child.wait_with_output()?;
        if output.status.success() {
            out.write_all(&output.stdout)?;
        } else if output.status.signal() == Some(SIGKILL) {
            // Most likely the memory limit: die too, so the harness sees it.
            std::process::exit(1);
        } else {
            let request: Value = serde_json::from_str(&line)?;
            let reply = json!({"test": text(&request, "test"), "status": "crash", "results": []});
            serde_json::to_writer(&mut out, &reply)?;
            out.write_all(b"\n")?;
        }
        out.flush()?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn run(source: &str, spans: &[(usize, usize)]) -> Option<Vec<Value>> {
        let queries: Vec<Value> = spans
            .iter()
            .map(|(start, end)| json!({"id": "q", "file": "/a.ts", "start": start, "end": end}))
            .collect();
        check(&json!({"files": [{"name": "/a.ts", "text": source}], "queries": queries}))
    }

    #[test]
    fn answers_only_the_exact_span() {
        let results = run("const a = 1 + 2;\n", &[(10, 15), (10, 13), (6, 7)]).unwrap();
        assert_eq!(results[0]["type"], "3");
        assert_eq!(results[1]["reason"], "no-node");
        assert_eq!(results[2]["reason"], "no-node");
    }

    #[test]
    fn follows_an_import() {
        let results = check(&json!({
            "files": [
                {"name": "/.src/m.ts", "text": "export const x = 5;\n"},
                {"name": "/.src/b.ts", "text": "import { x } from \"./m\";\nx;\n"},
            ],
            "queries": [{"id": "q", "file": "/.src/b.ts", "start": 25, "end": 26}],
        }));
        assert_eq!(results.unwrap()[0]["type"], "5");
    }

    #[test]
    fn a_file_it_cannot_parse_is_a_parse_error() {
        assert!(run("const = ;\n", &[]).is_none());
    }

    #[test]
    fn an_import_of_a_file_it_cannot_parse_keeps_the_other_answers() {
        let results = check(&json!({
            "files": [
                {"name": "/bad.ts", "text": "const = ;\n"},
                {"name": "/a.ts", "text": "import { x } from \"./bad\";\n1 + 2;\n"},
                {"name": "/b.ts", "text": "import { x } from \"./bad\";\n2 + 3;\n"},
            ],
            "queries": [
                {"id": "a", "file": "/a.ts", "start": 27, "end": 32},
                {"id": "b", "file": "/b.ts", "start": 27, "end": 32},
                {"id": "bad", "file": "/bad.ts", "start": 0, "end": 5},
            ],
        }))
        .unwrap();
        assert_eq!(results[0]["type"], "3");
        assert_eq!(results[1]["type"], "5");
        assert_eq!(results[2]["reason"], "no-module");
    }

    #[test]
    fn declines_the_error_type() {
        let results = run("const a = missing;\n", &[(10, 17)]).unwrap();
        assert_eq!(results[0]["reason"], "error-type");
    }

    #[test]
    fn a_test_without_entry_files_declines() {
        let results = check(&json!({
            "files": [{"name": "/a.json", "text": "{}"}],
            "queries": [{"id": "q", "file": "/a.json", "start": 0, "end": 2}],
        }));
        assert_eq!(results.unwrap()[0]["reason"], "no-module");
    }
}
