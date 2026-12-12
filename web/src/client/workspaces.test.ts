import { describe, expect, it } from "vitest";
import type { ProjectInfo, SessionInfo, WorkspaceInfo } from "./protocol";
import { groupSessions, workspaceName } from "./workspaces";

const app: ProjectInfo = { id: "prj:/w/app", root: "/w/app", name: "app", created: 1 };
const inbox: ProjectInfo = { id: "prj:inbox", root: "/d/inbox", name: "inbox", inbox: true, created: 0 };
const main: WorkspaceInfo = { id: "wks:/w/app", project: app.id, isolation: "project", directory: "/w/app", created: 1 };
const fix: WorkspaceInfo = {
  id: "wks:fix", project: app.id, isolation: "worktree", directory: "/d/wt/fix", branch: "wada/fix", created: 2,
};
const box: WorkspaceInfo = { id: "wks:inbox", project: inbox.id, isolation: "project", directory: "/d/inbox", created: 0 };

function session(id: string, directory: string, updated: number, workspace?: string): SessionInfo {
  return { id, title: id, directory, updated, workspace };
}

describe("groupSessions", () => {
  it("files sessions under projects and workspaces, the inbox last", () => {
    const groups = groupSessions(
      [
        session("a", "/w/app", 1),
        session("b", "/d/wt/fix", 3, "wks:fix"),
        session("c", "/w/app", 2),
        session("d", "/d/inbox", 4),
        session("e", "/elsewhere", 5),
      ],
      [inbox, app],
      [box, fix, main]
    );
    expect(groups.map((g) => g.name)).toEqual(["app", "Inbox", "Other"]);
    expect(groups[0].workspaces.map((w) => [w.name, w.detail, w.sessions.map((s) => s.id)])).toEqual([
      ["app", "/w/app", ["c", "a"]],
      ["wada/fix", "wada/fix", ["b"]],
    ]);
    expect(groups[2].workspaces[0].sessions.map((s) => s.id)).toEqual(["e"]);
  });

  it("leaves out archived workspaces, keeps empty ones, and the inbox only with sessions", () => {
    const groups = groupSessions([session("a", "/d/wt/fix", 1)], [app, inbox], [main, box, { ...fix, archived: 9 }]);
    expect(groups.map((g) => g.name)).toEqual(["app", "Other"]);
    expect(groups[0].workspaces.map((w) => [w.name, w.sessions.length])).toEqual([["app", 0]]);
  });
});

describe("workspaceName", () => {
  it("prefers the title, then a worktree's branch, then the project's name", () => {
    expect(workspaceName({ ...fix, title: "Parser" }, app)).toBe("Parser");
    expect(workspaceName(fix, app)).toBe("wada/fix");
    expect(workspaceName(main, app)).toBe("app");
  });
});

it("assigns every session exactly once across all archive combinations", () => {
  for (let mask = 0; mask < 32; mask++) {
    const projects = [app, inbox].map((p, i) => ({ ...p, archived: mask & (1 << i) }));
    const spaces = [main, fix, box].map((w, i) => ({ ...w, archived: mask & (4 << i) }));
    const sessions = [
      session("directory", main.directory, 1),
      session("by-id", main.directory, 3, fix.id),
      session("missing", "/unknown", 2),
      session("inbox", box.directory, 5),
      session("fallback", main.directory, 4, "missing"),
    ];
    const groups = groupSessions(sessions, projects, spaces);
    const seen: string[] = [];
    for (const group of groups) {
      expect(group.project?.archived).toBeFalsy();
      for (const space of group.workspaces) {
        expect(space.workspace?.archived).toBeFalsy();
        expect(space.workspace?.project).toBe(group.project?.id);
        if (group.project?.inbox) expect(space.sessions.length).toBeGreaterThan(0);
        let last = Infinity;
        for (const s of space.sessions) {
          const active = spaces.filter((w) => !w.archived);
          const match = active.find((w) => w.id === s.workspace) ?? active.find((w) => w.directory === s.directory);
          const project = projects.find((p) => !p.archived && p.id === match?.project);
          expect(space.workspace).toBe(project ? match : undefined);
          expect(s.updated ?? 0).toBeLessThanOrEqual(last);
          last = s.updated ?? 0;
          seen.push(s.id);
        }
      }
    }
    expect(seen.sort()).toEqual(sessions.map((s) => s.id).sort());
  }
});
