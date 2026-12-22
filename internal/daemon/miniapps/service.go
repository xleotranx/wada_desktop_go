// Package miniapps validates and merges Hako OpenUI Lang mini-app programs
// without pulling native UI libraries into the headless daemon.
package miniapps

import (
	"fmt"
	"strings"

	"github.com/xleotranx/hako/openui"
)

var (
	textType   = openui.Type{Kind: openui.String}
	numberType = openui.Type{Kind: openui.Number}
	boolType   = openui.Type{Kind: openui.Bool}
	listType   = openui.Type{Kind: openui.List}
	anyType    = openui.Type{Kind: openui.Any}
	actionType = openui.Type{Kind: openui.Action}
	children   = openui.Type{Kind: openui.List, Elem: &openui.Type{Kind: openui.Component}}
)

func req(name string, t openui.Type) openui.Param {
	return openui.Param{Name: name, Type: t, Required: true}
}

func opt(name string, t openui.Type) openui.Param {
	return openui.Param{Name: name, Type: t}
}

func bind(name string, t openui.Type) openui.Param {
	return openui.Param{Name: name, Type: t, Bindable: true}
}

func alone(name string, t openui.Type) openui.Param {
	return openui.Param{Name: name, Type: t, Bindable: true, Alone: true}
}

// headlessLib declares the Hako App root and basic components purely for
// server-side syntax/structure validation without importing mygo/ui.
var headlessLib = &openui.Library{
	Root: "App",
	Components: map[string][]openui.Param{
		"App":         {req("title", textType), req("children", children), opt("subtitle", textType)},
		"Column":      {req("children", children)},
		"Row":         {req("children", children), opt("justify", textType)},
		"Grid":        {req("children", children), opt("columns", numberType)},
		"Card":        {req("children", children), opt("title", textType), opt("subtitle", textType)},
		"Tabs":        {req("tabs", children), alone("value", textType)},
		"Tab":         {req("label", textType), req("children", children)},
		"Section":     {req("title", textType), req("children", children), alone("open", boolType)},
		"Dialog":      {req("title", textType), req("children", children), alone("open", boolType)},
		"Divider":     nil,
		"Text":        {req("text", anyType), opt("tone", textType)},
		"Heading":     {req("text", anyType)},
		"Markdown":    {req("text", anyType)},
		"Code":        {req("code", anyType), opt("lang", textType)},
		"Badge":       {req("label", anyType), opt("tone", textType)},
		"Metric":      {req("label", textType), req("value", anyType), opt("delta", anyType)},
		"Stat":        {req("label", textType), req("value", anyType), opt("detail", anyType)},
		"Empty":       {req("title", textType), opt("subtitle", textType)},
		"Progress":    {req("value", numberType), opt("max", numberType), opt("label", textType)},
		"Callout":     {req("text", anyType), opt("tone", textType), opt("title", textType)},
		"Table":       {req("rows", listType), opt("columns", listType)},
		"List":        {req("items", listType)},
		"Button":      {req("label", anyType), req("action", actionType), opt("tone", textType), opt("confirm", textType)},
		"Input":       {req("label", textType), bind("value", textType), opt("placeholder", textType)},
		"TextInput":   {req("label", textType), bind("value", textType), opt("placeholder", textType)},
		"TextArea":    {req("label", textType), bind("value", textType), opt("placeholder", textType)},
		"NumberInput": {req("label", textType), bind("value", numberType), opt("min", numberType), opt("max", numberType), opt("step", numberType), opt("onChange", actionType)},
		"Checkbox":    {req("label", textType), bind("checked", boolType)},
		"Toggle":      {req("label", textType), bind("checked", boolType)},
		"Select":      {req("label", textType), bind("value", textType), req("options", listType)},
		"Segmented":   {req("label", textType), bind("value", textType), req("options", listType)},
		"Slider":      {req("label", textType), bind("value", numberType), opt("min", numberType), opt("max", numberType)},
		"DateInput":   {req("label", textType), bind("value", textType)},
		"Form":        {req("title", textType), req("children", children), req("submit", textType), req("action", actionType)},
		"BarChart":    {req("data", listType), opt("x", textType), opt("y", textType), opt("title", textType)},
		"LineChart":   {req("data", listType), opt("x", textType), opt("y", textType), opt("title", textType)},
		"PieChart":    {req("data", listType), opt("label", textType), opt("value", textType), opt("title", textType)},
	},
	Functions: map[string]openui.Func{
		"Append":       {Params: []openui.Param{req("list", listType), req("item", anyType)}, Call: returnList},
		"Update":       {Params: []openui.Param{req("list", listType), req("id", anyType), req("patch", anyType)}, Call: returnList},
		"UpdateAll":    {Params: []openui.Param{req("list", listType), req("patch", anyType)}, Call: returnList},
		"Remove":       {Params: []openui.Param{req("list", listType), req("id", anyType)}, Call: returnList},
		"Has":          {Params: []openui.Param{req("list", listType), req("value", anyType)}, Call: returnFalse},
		"Toggle":       {Params: []openui.Param{req("list", listType), req("value", anyType)}, Call: returnList},
		"Unique":       {Params: []openui.Param{req("list", listType)}, Call: returnList},
		"Streak":       {Params: []openui.Param{req("dates", listType)}, Call: returnZero},
		"Search":       {Params: []openui.Param{req("list", listType), req("query", textType)}, Call: returnList},
		"Join":         {Params: []openui.Param{req("list", listType), opt("sep", textType)}, Call: returnEmpty},
		"Csv":          {Params: []openui.Param{req("list", listType), opt("fields", listType), opt("titles", listType)}, Call: returnEmpty},
		"Money":        {Params: []openui.Param{req("value", numberType), opt("currency", textType)}, Call: returnEmpty},
		"FormatNumber": {Params: []openui.Param{req("value", numberType), opt("decimals", numberType)}, Call: returnEmpty},
		"Pow":          {Params: []openui.Param{req("base", numberType), req("exp", numberType)}, Call: returnZero},
		"Today":        {Call: returnToday},
		"FormatDate":   {Params: []openui.Param{req("date", textType), opt("long", boolType)}, Call: returnEmpty},
		"AddDays":      {Params: []openui.Param{req("date", textType), req("days", numberType)}, Call: returnEmpty},
		"DaysUntil":    {Params: []openui.Param{req("date", textType)}, Call: returnZero},
	},
	Actions: map[string][]openui.Param{
		"Copy": {req("text", anyType)},
	},
}

func returnList(args map[string]any) (any, error) {
	if l, ok := args["list"].([]any); ok {
		return l, nil
	}
	return []any{}, nil
}

func returnFalse(map[string]any) (any, error) { return false, nil }
func returnZero(map[string]any) (any, error)  { return float64(0), nil }
func returnEmpty(map[string]any) (any, error) { return "", nil }
func returnToday(map[string]any) (any, error) { return "2026-01-01", nil }

// Merge applies an OpenUI Lang patch onto an existing program.
func Merge(base, patch string) string {
	return openui.Merge(base, patch)
}

// Check validates OpenUI Lang syntax and that a root App(...) element exists.
// It returns syntax/structural problems without rejecting valid Hako components
// unknown to the minimal headless schema.
func Check(source string) (problems []string, ok bool) {
	src := strings.TrimSpace(source)
	if src == "" {
		return []string{"program is empty"}, false
	}
	rt := openui.NewRuntime(headlessLib, nil)
	rt.SetProgram(src, false)
	if rt.Tree() == nil {
		var out []string
		for _, p := range rt.Problems() {
			out = append(out, p.String())
		}
		if len(out) == 0 {
			out = append(out, "program must start with root = App(\"Title\", [...])")
		}
		return out, false
	}
	for _, p := range rt.Problems() {
		msg := p.String()
		// Unknown component/function/action names are checked strictly on desktop
		// where the full Hako miniapp component library lives.
		if strings.Contains(msg, "no component") || strings.Contains(msg, "unknown component") ||
			strings.Contains(msg, "no function") || strings.Contains(msg, "unknown function") ||
			strings.Contains(msg, "no action") || strings.Contains(msg, "unknown action") {
			continue
		}
		problems = append(problems, msg)
	}
	return problems, true
}

// FormatProblems formats validation problems for an agent tool response.
func FormatProblems(problems []string) string {
	if len(problems) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("OpenUI Lang validation problems:\n")
	for _, p := range problems[:min(len(problems), 20)] {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	return b.String()
}
