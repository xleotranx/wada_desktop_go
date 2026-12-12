"""Run from the Wada checkout with python3 -I scripts/replay_retired.py.

Uses temporary git archives, the historical go.mod files, and local fake
providers. No source changes in the working checkout. Optional arguments
select one or more of the listed seven-character revisions.
"""

import os
import re
import subprocess
import sys
import json
import tempfile
from pathlib import Path

PACKAGES = {
    "8136e4a": ("8136e4a8b59effbc51f68a6e2c4516d7ee95ece1", "plugins/video"),
    "0be5f74": ("0be5f743cc006fb803139cea26c23fe136c50520", "plugins/video"),
    "c002233": ("c0022336f995622cf9a4cbb54808e5357548094e", "plugins/pig"),
    "54cfa55": ("54cfa55de7b78fa3f8e400c9da56b9638f9c8bbf", "plugins/workflow"),
    "af07c50": ("af07c50a67d34a518a99a4cd48475be200c47f08", "plugins/chat"),
    "aff565b": ("aff565be7c529a0082c9d3d4c8df0232e2a31613", "plugins/workers"),
    "24d06d8": ("24d06d8336e0e6ba5d882097a1ed15bc1c82f4d5", "daemon/pig"),
}


def apply_cases(revision, folder):
    cases = []

    def vary(name, variable, values, *substitutions):
        (source,) = [
            p
            for p in folder.glob("*_test.go")
            if "func Test" + name + "(" in p.read_text()
        ]
        text = source.read_text()
        start = text.index("{", text.index("func Test" + name + "(")) + 1
        end = text.index("\n}", start)
        body = text[start:end]
        for before, after in substitutions:
            if before not in body:
                raise ValueError((name, before))
            body = body.replace(before, after)
        source.write_text(
            text[:start]
            + "\nfor _, "
            + variable
            + " := range "
            + values
            + ' {\nt.Run("variant",func(t *testing.T){'
            + body
            + "\n})\n}"
            + text[end:]
        )
        cases.append(name)

    if revision == "8136e4a":
        for name in re.findall(
            r"func Test(\w+)\(", (folder / "ui_test.go").read_text()
        ):
            if name == "AShortClipStillMoves":
                vary(
                    name,
                    "width",
                    "[]float32{720,778,820}",
                    ("const w = float32(778)", "w := width"),
                )
            elif name == "AddingASceneShowsTheRoot":
                vary(
                    name,
                    "position",
                    "[]float64{0,1,3}",
                    ("f.p.newScene()", "f.p.seekLocal(position)\nf.p.newScene()"),
                )
            elif name == "TheWordsFollowTheFileUnlessTheUserTyped":
                vary(
                    name,
                    "draft",
                    '[]string{"My title","Dòng chữ","Two words"}',
                    ('"My title"', "draft"),
                )
            elif name == "LastLinesSkipsProgress":
                vary(
                    name,
                    "progress",
                    '[]string{"5","10","99"}',
                    ('pct\\": 10}', 'pct\\": "+progress+"}'),
                )
            elif name == "TheHeaderFitsANarrowEditor":
                vary(name, "width", "[]int{600,620,640}", ("f, 620,", "f, width,"))
            else:
                vary(name, "width", "[]int{1400,1440,1500}", ("f, 1440,", "f, width,"))
        vary(
            "PlaybackAdvancesTheClock",
            "from",
            "[]float64{1,4,7.5}",
            ("= 7.5", "= from"),
            ("< 7.6", "< from+0.1"),
        )
        (folder / "zoom_property_test.go").write_text(r"""package video

import (
	"github.com/egoist/mygo/ui"
	"path/filepath"
	"testing"
)

func TestZoomShortcutRoundTrip(t *testing.T) {
	for _, width := range []float32{440, 720, 1200} {
		f := start(t)
		f.open(t, filepath.Join(f.dir, "videos", "video-1"))
		f.p.tlWidth = width
		f.p.viewZoom = 1
		if !f.p.timelineInput(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Cmd, Key: ui.KeyEqual}) || f.p.viewZoom <= 1 {
			t.Fatal("zoom in")
		}
		if !f.p.timelineInput(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Cmd, Key: ui.KeyMinus}) || f.p.viewZoom != 1 {
			t.Fatal("zoom out")
		}
		f.p.viewStart, f.p.viewZoom = 1, 2
		if !f.p.timelineInput(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Cmd, Key: ui.Key0}) || f.p.viewStart != 0 || f.p.viewZoom != 1 {
			t.Fatal("reset")
		}
	}
}
""")
        cases.append("ZoomShortcutRoundTrip")
        with (folder / "video_test.go").open("a") as source:
            source.write(r"""
func TestRenderCancellation(t *testing.T) {
	for _, navigate := range []bool{false, true} {
		f := start(t)
		f.open(t, filepath.Join(f.dir, "videos", "video-1"))
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "npx"), []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		f.p.render()
		if !f.p.rendering.Running() {
			t.Fatal("render did not start")
		}
		if navigate {
			f.chat.Open(agent.Session{ID: "other", Directory: f.dir})
		} else {
			f.p.rendering.Cancel()
		}
		f.h.Flush()
		if f.p.rendering.Running() || f.p.renderOut != "" || f.p.renderErr != "" || len(f.host.Opened) > 0 {
			t.Fatal("cancelled render published a result")
		}
	}
}
""")
        cases.append("RenderCancellation")
    elif revision == "0be5f74":
        vary(
            "ClosingCancelsInFlightPreviewConsumers",
            "position",
            "[]float64{1,2,3}",
            ("f.p.seek(2)", "f.p.seek(position)"),
        )
        vary(
            "VariableControlsFollowAgentChangesWithoutLosingUnrelatedDrafts",
            "draft",
            '[]string{"Unsaved local words","A","Nội dung"}',
            ('"Unsaved local words"', "draft"),
        )
        vary(
            "FocusingAFindingUsesTheScenesRootTime",
            "offset",
            "[]float64{1,2,4}",
            (", 4, 8,", ", offset, 8,"),
            ("playhead != 4", "playhead != offset"),
        )
        vary(
            "FocusedPlayheadFollowsASceneMovedByTheAgent",
            "offset",
            "[]float64{1,2,4}",
            (", 4, 8,", ", offset, 8,"),
            ("playhead != 6", "playhead != offset+2"),
        )
        vary(
            "FailedWritesPreserveUndoRedoAndTheTextDraft",
            "offset",
            "[]float64{1,2,3}",
            (", 1, 8,", ", offset, 8,"),
        )
        cases.extend(
            [
                "AgentCompletionRefreshesEveryProjectInput",
                "RenderCommandSuccessFailureAndMissingOutput",
            ]
        )
        vary(
            "RefreshDetectsDeletedAndNewAssetsButIgnoresRenders",
            "asset",
            '[]string{"assets/new.css","assets/style.css","assets/app.js"}',
            ('"assets/new.css"', "asset"),
        )
        vary(
            "RefreshCoalescesReadsAndKeepsTheLastAgentWrite",
            "burst",
            "[]int{1,5,20}",
            ("range 20", "range burst"),
        )
        vary(
            "RefreshWaitsForAnEditorMutation",
            "position",
            "[]float64{1,2,3}",
            (", 1, 8,", ", position, 8,"),
            ("Host.Start != 1", "Host.Start != position"),
        )
        vary(
            "PreviewPayloadUsesTheParsedSceneSnapshot",
            "title",
            '[]string{"Not yet parsed","New title","Updated"}',
            ('"Not yet parsed"', "title"),
        )
        vary(
            "UndoRestoresTheRootDurationAndRedoExtendsIt",
            "position",
            "[]float64{1,2,3}",
            (", 1, 8,", ", position, 8,"),
            ("duration() != 9", "duration() != 8+position"),
        )
        vary(
            "AgentChangesInvalidateHistoryButUnchangedTurnsKeepIt",
            "position",
            "[]float64{1,2,3}",
            (", 1, 8,", ", position, 8,"),
        )
        vary(
            "StoryboardPausesAndRestoresTheFocusedFrameOnFailure",
            "bad",
            '[]string{"invalid PNG","not an image","truncated"}',
            ('"invalid PNG"', "bad"),
        )
        vary(
            "RapidVariableEditsSendTheWholeSavedSnapshot",
            "value",
            '[]string{"First change","New heading","Updated"}',
            ('"First change"', "value"),
        )
        vary(
            "LoadFailureClosesStalePreviewAndNextCompletionRecovers",
            "bad",
            '[]string{"{ invalid JSON","{","["}',
            ('"{ invalid JSON"', "bad"),
        )
        vary(
            "RapidStructuredFieldSavesAreQueuedRatherThanDropped",
            "value",
            '[]string{"Latest headline","Updated","A new title"}',
            ('"Latest headline"', "value"),
        )
        vary(
            "SavingAComponentFieldPreservesAnotherFieldsDraft",
            "value",
            '[]string{"Not saved yet","draft","chưa lưu"}',
            ('"Not saved yet"', "value"),
        )
        for case in [
            "PreviewFitsAfterSwitchingProjectsAtTheSameSize",
            "PreviewFitIsRestoredAfterPageLoad",
            "ComponentSceneTimelineExplainsItsControls",
        ]:
            vary(case, "width", "[]int{1400,1440,1500}", ("f, 1440,", "f, width,"))
    elif revision == "aff565b":
        vary(
            "WorkerUpdatesRefreshWorktreesOnlyWhenTheyChange",
            "repeats",
            "[]int{1,3,8}",
            (
                "w.Status = agent.WorkerWaitingApproval",
                "for range repeats { w.Status = agent.WorkerWaitingApproval",
            ),
            ("time.Sleep(20", "}\ntime.Sleep(20"),
        )
    elif revision == "c002233":
        vary(
            "StructuredResultFallsBackToFencedText",
            "intro",
            '[]string{"","The plan.","Kế hoạch"}',
            ('"The plan.', 'intro+"'),
        )
        vary(
            "ResultFromTextFindsTheLastValidBlock",
            "intro",
            '[]string{"","Here is the plan.","Kế hoạch"}',
            ('"Here is the plan.', 'intro+"'),
        )
    elif revision == "54cfa55":
        cases.append("ContradictoryReviewResultsCannotPass")
        vary(
            "InstructionsFollowOrdinaryDeliveryAndWorkflowPhases",
            "instructions",
            '[]string{"Use only the selected project.","Line 1\\nLine 2","Bản nháp"}',
            ('"Use only the selected project."', "instructions"),
            ('"Use only the selected project.\\n', 'instructions+"\\n'),
        )
    elif revision == "af07c50":
        vary(
            "CannotSendWhileATurnRuns",
            "draft",
            '[]string{"next","multiple words","tiếp tục"}',
            ('"next"', "draft"),
        )
    elif revision == "24d06d8":
        (folder / "delete_property_test.go").write_text(r"""package pig

import (
	"os"
	"path/filepath"
	"testing"
	"wada-desktop-go/internal/protocol"
)

func TestFailedMetadataDeletionRetainsSession(t *testing.T) {
	for _, n := range []int{1, 3} {
		rt, _ := newTestRuntime(t)
		s, err := rt.Create(t.Context(), protocol.CreateSessionRequest{Directory: t.TempDir(), Model: protocol.ModelRef{Provider: "wada-test", ID: "test-model"}})
		if err != nil {
			t.Fatal(err)
		}
		e, release, err := rt.acquire()
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(e.root, "metadata", s.ID+".json")
		release()
		if err := os.Rename(path, path+".original"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "busy"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		for range n {
			if rt.Delete(t.Context(), s.ID) == nil {
				t.Fatal("unexpected success")
			}
			if _, err := rt.Messages(t.Context(), s.ID); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(filepath.Join(path, "busy")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".original", path); err != nil {
			t.Fatal(err)
		}
		if err := rt.Delete(t.Context(), s.ID); err != nil {
			t.Fatal(err)
		}
	}
}
""")
        cases.append("FailedMetadataDeletionRetainsSession")
    return cases


def replay(revision):
    commit, subdir = PACKAGES[revision]
    package = "internal/" + subdir
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        with subprocess.Popen(
            ["git", "archive", commit, "go.mod", "go.sum", "internal"],
            stdout=subprocess.PIPE,
        ) as archive:
            subprocess.run(["tar", "-x", "-C", tmp], stdin=archive.stdout, check=True)
            if archive.wait():
                raise RuntimeError("git archive failed")
        cases = apply_cases(revision, root / package)
        env = dict(os.environ, GOWORK="off", WADA_DATA_DIR=str(root / "data"))
        result = subprocess.run(
            [
                "go",
                "test",
                "-json",
                "-count=1",
                "-timeout=120s",
                "-run",
                "^Test(" + "|".join(cases) + ")$",
                "./" + package,
            ],
            cwd=root,
            env=env,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
        )
        passed = set()
        for line in result.stdout.splitlines():
            try:
                event = json.loads(line)
            except json.JSONDecodeError:
                print(line)
                continue
            if event["Action"] == "pass" and "Test" in event:
                passed.add(event["Test"])
            if "Output" in event and event["Action"] in ("output", "build-output"):
                print(event["Output"], end="")
        missing = {"Test" + case for case in cases} - passed
        if missing:
            print(revision, "missing passing cases", sorted(missing))
        print(
            revision, len(cases) - len(missing), "of", len(cases), "passed", flush=True
        )
        return result.returncode == 0 and not missing


if __name__ == "__main__":
    outcomes = [replay(h) for h in (sys.argv[1:] or PACKAGES)]
    sys.exit(0 if all(outcomes) else 1)
