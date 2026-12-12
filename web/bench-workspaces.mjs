// Run with node web/bench-workspaces.mjs on a Node version with TypeScript support.
import { groupSessions } from "./src/client/workspaces.ts";

for (const count of [50, 500, 2500]) {
  const projects = Array.from({ length: count }, (_, i) => ({ id: String(i), name: String(i) }));
  const workspaces = projects.flatMap(({ id }) => [0, 1, 2].map((i) => ({
    id: id + "/" + i, project: id, directory: "/" + id + "/" + i,
    isolation: i ? "worktree" : "project", created: i,
  })));
  const sessions = workspaces.map(({ id, directory }) => ({ id, directory }));
  const samples = [];
  for (let i = 0; i < 15; i++) {
    const start = performance.now();
    const groups = groupSessions(sessions, projects, workspaces);
    samples.push(performance.now() - start);
    if (groups.length !== count) throw new Error("Missing projects");
  }
  console.log(count, "projects, median ms", samples.sort((a, b) => a - b)[7]);
}
