package pig

import (
	"slices"

	"wada-desktop-go/internal/protocol"
)

type builtinSkill struct {
	id          string
	name        string
	description string
	body        string
}

var builtinSkills = []builtinSkill{
	{
		id:          "wada-builtin:handoff",
		name:        "handoff",
		description: "Package context, create an isolated Git worktree, and hand off implementation to a worker agent.",
		body: `You are running a Wada orchestration **handoff**.

Follow these steps:
1. Call ` + "`list_profiles`" + ` and ` + "`list_providers`" + ` to see available worker profiles and harnesses.
2. Call ` + "`create_workspace`" + ` with ` + "`isolation: \"worktree\"`" + ` and a short task ` + "`slug`" + ` so the worker edits in isolation.
3. Call ` + "`spawn_agent`" + ` in that ` + "`workspace_id`" + ` using the best-fit profile (or ` + "`provider: \"pig\"`" + ` / an external CLI harness).
4. Call ` + "`send_agent`" + ` with a self-contained handoff brief containing:
   - Goal and acceptance criteria
   - Exact files, symbols, and design decisions already established
   - Constraints, edge cases, and verification commands to run before finishing
5. Call ` + "`wait_agent`" + ` until the worker finishes, then inspect its work with ` + "`inspect_agent_diff`" + ` and ` + "`read_agent_output`" + `.
6. Summarize the worker's result, branch/worktree, diff summary, and any remaining follow-ups for the user.`,
	},
	{
		id:          "wada-builtin:committee",
		name:        "committee",
		description: "Fan out independent analyses across multiple agents/providers, then synthesize consensus and disagreements.",
		body: `You are running a Wada orchestration **committee** for independent multi-perspective analysis.

Follow these steps:
1. Call ` + "`list_profiles`" + ` and ` + "`list_providers`" + ` to pick at least two distinct agents (prefer different providers or profiles when available; fall back to two ` + "`provider: \"pig\"`" + ` workers with distinct roles).
2. Spawn each committee member with ` + "`spawn_agent`" + ` in read-only ` + "`mode: \"ask\"`" + ` (no file edits needed).
3. Send each member the same clearly framed problem statement via ` + "`send_agent`" + `, instructing them to inspect the codebase read-only and return concrete evidence (file paths, root causes, trade-offs, and recommendations) without modifying files.
4. Call ` + "`wait_agent`" + ` for all committee members, then read every member's response with ` + "`read_agent_output`" + `.
5. Synthesize a concise report highlighting:
   - **Consensus**: points where all members agree with verified code evidence
   - **Disagreements / blind spots**: where members differed and why
   - **Recommendation**: your concrete next step`,
	},
	{
		id:          "wada-builtin:advisor",
		name:        "advisor",
		description: "Spawn a read-only second-opinion worker to review a plan, diff, or tricky question without editing files.",
		body: `You are consulting a Wada **advisor** for an independent second opinion.

Follow these steps:
1. Call ` + "`list_profiles`" + ` and ` + "`list_providers`" + ` to pick a strong reviewer/advisor profile (or ` + "`provider: \"pig\"`" + ` / another available harness).
2. Spawn one read-only worker via ` + "`spawn_agent`" + ` with ` + "`mode: \"ask\"`" + `.
3. Send a focused question via ` + "`send_agent`" + ` including the exact files, design trade-off, or diff to evaluate, explicitly telling the advisor NOT to edit any files.
4. Call ` + "`wait_agent`" + ` and retrieve the advisor's analysis with ` + "`read_agent_output`" + `.
5. Present the advisor's critique alongside your own assessment and stop the advisor with ` + "`stop_agent`" + ` once done.`,
	},
	{
		id:          "wada-builtin:miniapp",
		name:        "miniapp",
		description: "Build interactive native Hako OpenUI Lang mini-apps displayed beside the chat.",
		body: `Build interactive native desktop mini-apps with **OpenUI Lang** via ` + "`app_create`" + `, ` + "`app_update`" + `, ` + "`app_get`" + `, ` + "`app_list`" + `, and ` + "`app_open`" + `.

# Syntax
- One statement per line: ` + "`name = expression`" + `. Always start with ` + "`root = App(\"Title\", [...])`" + `.
- No prose, no code fences, no HTML, no JavaScript.
- State: ` + "`$items = []`" + ` declares user-editable reactive state preserved across ` + "`app_update`" + `.
- Functions: ` + "`@Count(list)`" + `, ` + "`@Sum`" + `, ` + "`@Avg`" + `, ` + "`@Min`" + `, ` + "`@Max`" + `, ` + "`@First`" + `, ` + "`@Last`" + `, ` + "`@Round(n, d)`" + `, ` + "`@Filter(list, \"field\", \"==\", val)`" + `, ` + "`@Sort(list, \"field\", \"desc\")`" + `, ` + "`@Search(list, query)`" + `, ` + "`@Append(list, item)`" + `, ` + "`@Update(list, id, patch)`" + `, ` + "`@Remove(list, id)`" + `, ` + "`@Each(list, \"item\", template)`" + `.
- Actions: ` + "`@Set($x, val)`" + `, ` + "`@Reset($x)`" + `, ` + "`@Action([step1, step2])`" + `, ` + "`@ToAssistant(\"message\")`" + ` (sends a message back to this chat), ` + "`@Copy(text)`" + `, ` + "`@OpenUrl(\"https://...\")`" + `.
- Read-only workspace queries: ` + "`data = Query(\"workspace.info\", {}, {})`" + `, ` + "`files = Query(\"workspace.files\", {query: $q}, {rows: []})`" + `, ` + "`sessions = Query(\"workspace.sessions\", {}, {rows: []})`" + `, ` + "`services = Query(\"workspace.services\", {}, {rows: []})`" + `, ` + "`file = Query(\"workspace.read_file\", {path: \"README.md\"}, {text: \"\"})`" + `.
- Components: ` + "`App`" + `, ` + "`Column`" + `, ` + "`Row`" + `, ` + "`Grid`" + `, ` + "`Card`" + `, ` + "`Tabs`" + `, ` + "`Tab`" + `, ` + "`Section`" + `, ` + "`Dialog`" + `, ` + "`Divider`" + `, ` + "`Text`" + `, ` + "`Heading`" + `, ` + "`Markdown`" + `, ` + "`Code`" + `, ` + "`Badge`" + `, ` + "`Metric`" + `, ` + "`Stat`" + `, ` + "`Empty`" + `, ` + "`Progress`" + `, ` + "`Callout`" + `, ` + "`Table`" + `, ` + "`Button`" + `, ` + "`TextInput`" + `, ` + "`TextArea`" + `, ` + "`NumberInput`" + `, ` + "`Checkbox`" + `, ` + "`Select`" + `, ` + "`Segmented`" + `, ` + "`Slider`" + `, ` + "`DateInput`" + `, ` + "`Form`" + `, ` + "`BarChart`" + `, ` + "`LineChart`" + `, ` + "`PieChart`" + `.`,
	},
}

// BuiltinSkills returns Wada's built-in orchestration skills.
func BuiltinSkills() []protocol.Skill {
	out := make([]protocol.Skill, 0, len(builtinSkills))
	for _, s := range builtinSkills {
		out = append(out, protocol.Skill{
			ID:          s.id,
			Name:        s.name,
			Description: s.description,
		})
	}
	return out
}

// ReadBuiltinSkill resolves a built-in skill by ID.
func ReadBuiltinSkill(id string) (name, body string, ok bool) {
	i := slices.IndexFunc(builtinSkills, func(s builtinSkill) bool { return s.id == id })
	if i < 0 {
		return "", "", false
	}
	return builtinSkills[i].name, builtinSkills[i].body, true
}
