#!/bin/sh
# Read-only consistency check for the bridge's MCP tools. POSIX sh, no edits.
# For every tool name listed in go-bridge/mcp.go (mcpToolList) and
# go-bridge/mcp_local_tools.go (mcpLocalTokenToolDefs) it prints:
#   handler  - "kind" (mcpToolKinds), "local" (isLocalTokenTool), "both"
#              (local_agent_task: refusal on the server, real run in the
#              stdio proxy) or MISSING
#   gate     - "side-effect" (staticMCPSideEffectTools), "client"
#              (mcpClientAllowedTools), "split" (tiiny_webapp_control) or
#              "admin" (default: everything else needs the admin token)
#   docs     - which of mcp-setup.md, the client-setup skill and SPEC.md name it
#   cdocs    - in which of those three files the name sits in the
#              "any client token" list ("y" there must match gate=client)
# It also compares the mcpToolKind constants with the handlers array in
# executeMCPTool name by name and in order (mcpToolX must pair with
# b.executeMCPX), checks the tool count written in go-bridge/mcp-setup.md,
# and warns when a tool name is written into go-bridge/webui.html.
# Exit 0 when all is consistent, 1 otherwise.
set -eu

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
G="$ROOT/go-bridge"
MCP="$G/mcp.go"
LOCAL="$G/mcp_local_tools.go"
HAND="$G/mcp_tool_handlers.go"
WEBUI="$G/webui.html"
DOC1="$G/mcp-setup.md"
DOC2="$ROOT/skills/tiiny-client-setup/SKILL.md"
DOC3="$ROOT/SPEC.md"
fail=0

# block FILE START_REGEX: lines from START_REGEX to the first line that is "}"
# or ")" alone (end of a top-level var, const or func block).
block() {
	awk -v start="$2" '$0 ~ start { on = 1 } on { print } on && /^[})]$/ { exit }' "$1"
}

names() { grep -o -E '"[a-z][a-z0-9_]*"' | tr -d '"'; }

tools="$( { block "$MCP" '^func mcpToolList'; block "$LOCAL" '^func mcpLocalTokenToolDefs'; } |
	sed -n -E 's/.*"name": +"([a-z][a-z0-9_]*)",.*/\1/p')"
kinds="$(block "$HAND" '^var mcpToolKinds' | grep -E '^[[:space:]]+"' | sed 's/:.*//' | names)"
locals="$(awk '/^func isLocalTokenTool/ { on = 1 } on && /default:/ { exit } on' "$LOCAL" | names)"
side="$(block "$MCP" '^var staticMCPSideEffectTools' | grep -E '^[[:space:]]+"' | sed 's/:.*//' | names)"
client="$(block "$MCP" '^var mcpClientAllowedTools' | grep -E '^[[:space:]]+"' | sed 's/:.*//' | names)"

# The "any client token" part of each doc.
cdoc1="$(awk '/^### Any client token/ { on = 1; next } /^### / { on = 0 } on' "$DOC1")"
cdoc2="$(grep -E '^- \*\*Any client token:\*\*' "$DOC2" || true)"
cdoc3="$(grep -o -E 'with any client token:.*With the admin token only' "$DOC3" || true)"
for v in cdoc1 cdoc2 cdoc3; do
	eval "[ -n \"\$$v\" ]" || { echo "FAIL: cannot find the any-client-token list ($v); the doc layout changed"; fail=1; }
done

has() { printf '%s\n' "$2" | grep -qx "$1"; }
indoc() { grep -q -w -- "$1" "$2" && printf 'y' || printf '-'; }
intext() { printf '%s\n' "$2" | grep -q -w -- "$1" && printf 'y' || printf '-'; }

printf '%-24s %-8s %-12s %-5s %s\n' TOOL HANDLER GATE DOCS CDOCS
total=0
for t in $tools; do
	total=$((total + 1))
	h='MISSING'
	if has "$t" "$kinds" && has "$t" "$locals"; then h='both'; elif has "$t" "$kinds"; then h='kind'; elif has "$t" "$locals"; then h='local'; fi
	gate='admin'
	if has "$t" "$side"; then gate='side-effect'; elif has "$t" "$client"; then gate='client'; fi
	[ "$t" = 'tiiny_webapp_control' ] && gate='split'
	d="$(indoc "$t" "$DOC1")$(indoc "$t" "$DOC2")$(indoc "$t" "$DOC3")"
	c="$(intext "$t" "$cdoc1")$(intext "$t" "$cdoc2")$(intext "$t" "$cdoc3")"
	printf '%-24s %-8s %-12s %-5s %s\n' "$t" "$h" "$gate" "$d" "$c"
	[ "$h" = 'MISSING' ] && { echo "  FAIL: $t has no handler (mcpToolKinds or isLocalTokenTool)"; fail=1; }
	[ "$d" = 'yyy' ] || { echo "  FAIL: $t is missing from a tool list in the docs"; fail=1; }
	case "$gate" in
	client) [ "$c" = 'yyy' ] || { echo "  FAIL: $t is open to client tokens but a doc does not list it under any client token"; fail=1; } ;;
	split) ;;
	*) [ "$c" = '---' ] || { echo "  FAIL: $t needs the admin token but a doc lists it under any client token"; fail=1; } ;;
	esac
	if [ -f "$WEBUI" ] && grep -q -w -- "$t" "$WEBUI"; then
		echo "  WARN: $t is written into go-bridge/webui.html; the page should ask the server (listMcpTools)"
	fi
done

# The ext_ prefix belongs to external MCP servers (ext_<server>__<tool>,
# added at run time); no static tool may use it.
for t in $tools $kinds $locals $side $client; do
	case "$t" in ext_*) echo "FAIL: static tool $t uses the ext_ prefix reserved for external MCP servers"; fail=1 ;; esac
done

for t in $side $client; do
	has "$t" "$tools" || { echo "FAIL: $t is in a gate table but not in tools/list"; fail=1; }
done

# mcpToolX constants and b.executeMCPX handlers, in order, as "X".
consts="$(block "$HAND" '^const [(]' |
	sed -n -E 's/^[[:space:]]+mcpTool([A-Za-z]+).*/\1/p')"
hands="$(awk '/handlers := \[\.\.\.\]mcpToolHandler\{/ { on = 1; next } on && /^[[:space:]]*\}/ { exit } on' "$MCP" |
	sed -n -E 's/^[[:space:]]*b\.executeMCP([A-Za-z]+),.*/\1/p')"
nconst="$(printf '%s\n' "$consts" | grep -c .)"
nhand="$(printf '%s\n' "$hands" | grep -c .)"
echo "mcpToolKind constants: $nconst, handlers in executeMCPTool: $nhand"
if [ "$consts" != "$hands" ]; then
	echo "FAIL: constants and handlers differ in name or order (mcpToolX must sit at the position of b.executeMCPX)"
	i=1
	while [ "$i" -le "$nconst" ] || [ "$i" -le "$nhand" ]; do
		a="$(printf '%s\n' "$consts" | sed -n "${i}p")"
		b="$(printf '%s\n' "$hands" | sed -n "${i}p")"
		[ "$a" = "$b" ] || echo "  position $i: mcpTool${a:-(none)} -> b.executeMCP${b:-(none)}"
		i=$((i + 1))
	done
	fail=1
fi

doccount="$(grep -o -E 'returns [0-9]+ tools' "$DOC1" | grep -o -E '[0-9]+' || echo '?')"
echo "tools listed: $total, go-bridge/mcp-setup.md says: $doccount"
[ "$doccount" = "$total" ] || { echo "FAIL: update the count in go-bridge/mcp-setup.md"; fail=1; }

[ "$fail" = 0 ] && echo "check-tools: OK" || echo "check-tools: FAIL"
exit "$fail"
