package runner

import (
	"fmt"
	"regexp"
	"strings"
)

// Option kinds for the option table (issue #13).
const (
	kindBool   = "bool"
	kindEnum   = "enum"   // one word: target, module, ...
	kindList   = "list"   // comma-separated words or paths: lib, types, ...
	kindNumber = "number" // a non-negative integer
	kindString = "string" // a free-form value: paths, factory names, ...
)

// options lists the `// @name` options the pinned corpus uses, by kind.
// Values of a listed option must fit its kind; any other name is passed
// with the generic checks only (no NUL or line break, at most 4 KiB), since
// tests also carry harness directives and deliberate unknown options.
var options = map[string]string{}

func init() {
	for kind, names := range map[string]string{
		kindBool: `strict declaration noemit allowjs checkjs notypesandsymbols noemithelpers noimplicitany
			strictnullchecks experimentaldecorators sourcemap nounusedlocals traceresolution noimplicitreferences
			skiplibcheck nounusedparameters emitdeclarationonly allowunreachablecode usedefineforclassfields
			esmoduleinterop importhelpers removecomments isolatedmodules emitdecoratormetadata alwaysstrict
			fullemitpaths resolvejsonmodule allowunusedlabels noimplicitoverride exactoptionalpropertytypes
			noimplicitthis downleveliteration verbatimmodulesyntax isolateddeclarations noimplicitreturns
			declarationmap preserveconstenums strictpropertyinitialization skipdefaultlibcheck pretty
			suppressoutputpathcheck nouncheckedindexedaccess usecasesensitivefilenames allowsyntheticdefaultimports
			useunknownincatchvariables nolib nouncheckedsideeffectimports rewriterelativeimportextensions
			noimplicitusestrict inlinesourcemap strictfunctiontypes preservevalueimports noemitonerror
			libreplacement incremental allowarbitraryextensions noresolve inlinesources allowimportingtsextensions
			nofallthroughcasesinswitch composite strictbuiltiniteratorreturn nocheck keyofstringsonly
			erasablesyntaxonly suppressimplicitanyindexerrors stripinternal strictbindcallapply
			resolvepackagejsonexports nopropertyaccessfromindexsignature noerrortruncation listfilesonly
			suppressexcesspropertyerrors stabletypeordering resolvepackagejsonimports preservesymlinks
			nostrictgenericchecks emitbom allowumdglobalaccess`,
		kindEnum:   `target module moduleresolution jsx newline moduledetection importsnotusedasvalues ignoredeprecations`,
		kindList:   `lib types typeroots customconditions`,
		kindNumber: `maxnodemodulejsdepth`,
		kindString: `outdir outfile out rootdir declarationdir baseurl sourceroot maproot tsbuildinfofile jsxfactory
			jsxfragmentfactory jsximportsource reactnamespace`,
	} {
		for _, n := range strings.Fields(names) {
			options[n] = kind
		}
	}
}

var (
	enumValue   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	listValue   = regexp.MustCompile(`^[A-Za-z0-9._@/*-]{1,256}$`)
	numberValue = regexp.MustCompile(`^[0-9]{1,9}$`)
)

// checkOption checks one option value against the option table.
func checkOption(name, value string) error {
	if strings.ContainsAny(value, "\x00\r\n") || len(value) > 4096 {
		return fmt.Errorf("bad value for option %s", name)
	}
	ok := true
	switch options[name] {
	case kindBool:
		v := strings.ToLower(strings.TrimSpace(value))
		ok = v == "true" || v == "false"
	case kindEnum:
		ok = enumValue.MatchString(strings.TrimSpace(value))
	case kindNumber:
		ok = numberValue.MatchString(strings.TrimSpace(value))
	case kindList:
		for _, p := range strings.Split(value, ",") {
			if p = strings.TrimSpace(p); p != "" && !listValue.MatchString(p) {
				ok = false
			}
		}
	}
	if !ok {
		return fmt.Errorf("value %q does not fit option %s (%s)", value, name, options[name])
	}
	return nil
}
