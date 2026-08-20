#!/usr/bin/env bash
# Applies the ScriptWriter-specific TinyGo reflect patches so the app compiles
# and runs on Cloudflare Workers. Idempotent: safe to run multiple times.
#
# Background: Go's text/template engine calls reflect.Type.NumOut() /
# Value.MethodByName() / Value.FieldByIndexErr() while rendering templates.
# TinyGo's reflect lacks function-signature metadata and method lookup, so
# those calls panic — which killed every page render on the deployed worker.
# We patch the TinyGo sources (it compiles its stdlib from src on every
# build, so editing src is enough — no toolchain rebuild needed):
#
#   1. Value.Method / Value.MethodByName  -> return an invalid Value instead
#      of panicking. text/template's evalField calls MethodByName first and
#      falls through to FieldByName (which TinyGo implements) when it returns
#      invalid — field access keeps working.
#   2. Value.FieldByIndexErr (reflectlite) -> real implementation. TinyGo's
#      shipped copy was a stub that always errored, so nested/pointer field
#      access in templates failed even with the MethodByName fix.
#
# Uses exact string replacement (no regexes): the original bodies are the
# one-line panic/stub forms below, and a regex on "{}" would stop at the
# brace inside `return Value{}`.
#
# Usage: scripts/patch-tinygo.sh [TINYGO_ROOT]
#   TINYGO_ROOT defaults to /tmp/tinygo (where the build script looks).

set -euo pipefail

TINYGO_ROOT="${1:-${TINYGO_ROOT:-/tmp/tinygo}}"
echo "Patching TinyGo sources under $TINYGO_ROOT"

python3 - "$TINYGO_ROOT" <<'EOF'
import sys

root = sys.argv[1]

# --- 1. reflect/value.go: Method / MethodByName return invalid instead of
# ---    panicking ("unimplemented" in TinyGo v0.39.0).
reflect_path = root + "/src/reflect/value.go"
src = open(reflect_path).read()
patched = 0
for name, orig in (
    ("Method", 'func (v Value) Method(i int) Value {\n\tpanic("unimplemented: (reflect.Value).Method()")\n}'),
    ("MethodByName", 'func (v Value) MethodByName(name string) Value {\n\tpanic("unimplemented: (reflect.Value).MethodByName()")\n}'),
):
    new = 'func (v Value) %s(%s) Value {\n\t// TinyGo has no method metadata; returning an invalid Value lets\n\t// text/template\'s evalField fall through to FieldByName.\n\treturn Value{}\n}' % (
        name,
        "i int" if name == "Method" else "name string",
    )
    if orig in src:
        src = src.replace(orig, new, 1)
        patched += 1
    elif new in src:
        pass  # already patched
    else:
        print(f"  WARNING: could not find original {name} body; is this TinyGo v0.39.0?")
open(reflect_path, "w").write(src)
print(f"  reflect/value.go: Method/MethodByName patched or already applied ({patched}/2 changed)")

# --- 2. reflectlite/value.go: FieldByIndexErr real implementation replaces
# ---    the always-erroring stub.
rl_path = root + "/src/internal/reflectlite/value.go"
src = open(rl_path).read()
orig = 'func (v Value) FieldByIndexErr(index []int) (Value, error) {\n\treturn Value{}, &ValueError{Method: "FieldByIndexErr"}\n}'
new = '''func (v Value) FieldByIndexErr(index []int) (Value, error) {
\tif len(index) == 1 {
\t\treturn v.Field(index[0]), nil
\t}
\tif v.Kind() != Struct {
\t\treturn Value{}, &ValueError{Method: "FieldByIndexErr", Kind: v.Kind()}
\t}
\tfor i, x := range index {
\t\tif i > 0 {
\t\t\tif v.Kind() == Pointer && v.typecode.elem().Kind() == Struct {
\t\t\t\tif v.IsNil() {
\t\t\t\t\treturn Value{}, &ValueError{Method: "FieldByIndex", Kind: Pointer}
\t\t\t\t}
\t\t\t\tv = v.Elem()
\t\t\t}
\t\t}
\t\tv = v.Field(x)
\t}
\treturn v, nil
}'''
if orig in src:
    src = src.replace(orig, new, 1)
    changed = "patched"
elif new in src:
    changed = "already applied"
else:
    print("  WARNING: could not find original FieldByIndexErr body; is this TinyGo v0.39.0?")
    changed = "NOT CHANGED"
open(rl_path, "w").write(src)
print(f"  reflectlite/value.go: FieldByIndexErr {changed}")
EOF

echo "TinyGo patch applied. Rebuild with: scripts/build-worker.sh"
