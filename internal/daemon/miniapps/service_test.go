package miniapps

import (
	"strings"
	"testing"
)

func TestCheckAcceptsHakoFunctionsAndActions(t *testing.T) {
	src := `root = App("Tasks", [
  TextInput("Filter", $q, "Search..."),
  Button("Ask", @ToAssistant("Review my list")),
  Table(shown)
])
$q = ""
$items = [{id: 1, title: "Alpha"}, {id: 2, title: "Beta"}]
shown = @Search($items, $q)
extra = @Append($items, {id: 3, title: "Gamma"})
updated = @Update(extra, 1, {title: "Alpha!"})
trimmed = @Remove(updated, 2)
today = @Today()
hasOne = @Has(["a"], "a")
`
	problems, ok := Check(src)
	if !ok {
		t.Fatalf("expected valid program, got problems: %v", problems)
	}
	if len(problems) != 0 {
		t.Fatalf("unexpected problems for valid Hako functions/actions: %v", problems)
	}
}

func TestCheckRejectsEmptyAndMissingRoot(t *testing.T) {
	if _, ok := Check("   "); ok {
		t.Fatal("expected empty source to fail")
	}
	if _, ok := Check("Sorry, I cannot build that."); ok {
		t.Fatal("expected prose without root App to fail")
	}
}

func TestMergePatchesStatements(t *testing.T) {
	base := "root = App(\"One\", [Text($t)])\n$t = \"hi\"\n"
	merged := Merge(base, "$t = \"hello\"")
	if !strings.Contains(merged, "$t = \"hello\"") {
		t.Fatalf("merged = %q, want updated $t", merged)
	}
	if !strings.Contains(merged, "root = App") {
		t.Fatalf("merged = %q, want preserved root", merged)
	}
}

func TestCheckReportsTypeAndArityErrorsOnKnownComponents(t *testing.T) {
	badArity := `root = App("Bad", [Progress(10, 100, "pct", "extra1", "extra2")])`
	problems, _ := Check(badArity)
	if len(problems) == 0 {
		t.Fatalf("expected arity problem for Progress, got none")
	}
	badType := `root = App("Bad", [Progress("not-a-number")])`
	problems, _ = Check(badType)
	if len(problems) == 0 {
		t.Fatalf("expected type problem for Progress, got none")
	}
}
