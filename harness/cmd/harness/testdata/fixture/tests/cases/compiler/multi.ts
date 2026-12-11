// @strict: true
// @filename: a.ts
export const a = "s";
// @filename: b.ts
import { a } from "./a";
const n = a.length;
