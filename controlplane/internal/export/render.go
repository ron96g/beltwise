package export

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// renderValue is the schema-driven generic renderer: objects become labelled fields and subsections (schema order,
// then remaining keys sorted), arrays of flat objects become tables, other arrays lists or subsections; strings are
// inlined as Markdown so Mermaid fences survive.
func renderValue(v any, schema map[string]any, level int) string {
	switch t := v.(type) {
	case map[string]any:
		return renderObject(t, schema, level)
	case []any:
		return renderArray(t, schemaItems(schema), level)
	default:
		return scalar(v) + "\n"
	}
}

func renderObject(obj map[string]any, schema map[string]any, level int) string {
	props, _ := schema["properties"].(map[string]any)
	var b strings.Builder
	var blocks []string
	for _, k := range keyOrder(obj, props) {
		val := obj[k]
		ps, _ := props[k].(map[string]any)
		label := label(k, ps)
		switch t := val.(type) {
		case map[string]any:
			blocks = append(blocks, heading(level, label)+renderObject(t, ps, level+1))
		case []any:
			if len(t) == 0 {
				continue
			}
			blocks = append(blocks, heading(level, label)+renderArray(t, schemaItems(ps), level+1))
		case string:
			if isBlock(t) {
				blocks = append(blocks, heading(level, label)+strings.TrimSpace(demoteHeadings(t, level+1))+"\n")
			} else {
				fmt.Fprintf(&b, "- **%s:** %s\n", label, t)
			}
		case nil:
		default:
			fmt.Fprintf(&b, "- **%s:** %s\n", label, scalar(t))
		}
	}
	out := b.String()
	if out != "" && len(blocks) > 0 {
		out += "\n"
	}
	return out + strings.Join(blocks, "\n")
}

func renderArray(arr []any, items map[string]any, level int) string {
	if flatObjects(arr) {
		return table(arr, items)
	}
	var b strings.Builder
	for i, e := range arr {
		switch t := e.(type) {
		case map[string]any:
			b.WriteString(heading(level, itemTitle(t, i)))
			b.WriteString(renderObject(t, items, level+1))
			b.WriteString("\n")
		case []any:
			b.WriteString(renderArray(t, schemaItems(items), level))
		default:
			s := scalar(t)
			fmt.Fprintf(&b, "- %s\n", strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n  "))
		}
	}
	return b.String()
}

// flatObjects reports whether every element is an object whose values are short scalars or scalar lists.
func flatObjects(arr []any) bool {
	for _, e := range arr {
		obj, ok := e.(map[string]any)
		if !ok {
			return false
		}
		for _, v := range obj {
			switch t := v.(type) {
			case map[string]any:
				return false
			case string:
				if isBlock(t) || len(t) > 200 {
					return false
				}
			case []any:
				for _, x := range t {
					if _, nested := x.(map[string]any); nested {
						return false
					}
				}
			}
		}
	}
	return len(arr) > 0
}

func table(arr []any, items map[string]any) string {
	props, _ := items["properties"].(map[string]any)
	union := map[string]any{}
	for _, e := range arr {
		for k, v := range e.(map[string]any) {
			union[k] = v
		}
	}
	cols := keyOrder(union, props)
	var b strings.Builder
	b.WriteString("|")
	for _, c := range cols {
		ps, _ := props[c].(map[string]any)
		b.WriteString(" " + label(c, ps) + " |")
	}
	b.WriteString("\n|" + strings.Repeat("---|", len(cols)) + "\n")
	for _, e := range arr {
		obj := e.(map[string]any)
		b.WriteString("|")
		for _, c := range cols {
			b.WriteString(" " + cell(scalar(obj[c])) + " |")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// keyOrder lists the object's keys: schema properties in declared order are unknown after decoding, so the schema's
// keys are used in a stable order — required/known ones first (sorted), then the rest sorted.
func keyOrder(obj map[string]any, props map[string]any) []string {
	var known, rest []string
	for k := range obj {
		if _, ok := props[k]; ok {
			known = append(known, k)
		} else {
			rest = append(rest, k)
		}
	}
	sort.Strings(known)
	sort.Strings(rest)
	pref := preferredFirst(known)
	return append(pref, rest...)
}

// preferredFirst puts identifying and summary fields first so a section reads top-down.
func preferredFirst(keys []string) []string {
	rank := map[string]int{"id": 0, "title": 1, "name": 2, "summary": 3, "description": 4, "outcome": 5}
	out := append([]string(nil), keys...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, iok := rank[out[i]]
		rj, jok := rank[out[j]]
		switch {
		case iok && jok:
			return ri < rj
		case iok != jok:
			return iok
		}
		return false
	})
	return out
}

func schemaItems(schema map[string]any) map[string]any {
	items, _ := schema["items"].(map[string]any)
	return items
}

func label(key string, schema map[string]any) string {
	if t, ok := schema["title"].(string); ok && t != "" {
		return t
	}
	return humanize(key)
}

// humanize turns camelCase / kebab-case into "Sentence case".
func humanize(key string) string {
	var b strings.Builder
	for i, r := range key {
		switch {
		case r == '-' || r == '_':
			b.WriteRune(' ')
		case r >= 'A' && r <= 'Z' && i > 0:
			b.WriteRune(' ')
			b.WriteRune(r + 32)
		default:
			b.WriteRune(r)
		}
	}
	s := b.String()
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func itemTitle(obj map[string]any, i int) string {
	for _, k := range []string{"id", "title", "name"} {
		if s, ok := obj[k].(string); ok && s != "" {
			if k == "id" {
				if t, ok := obj["title"].(string); ok && t != "" {
					return s + " — " + oneLine(t)
				}
			}
			return oneLine(s)
		}
	}
	return "Item " + strconv.Itoa(i+1)
}

func heading(level int, text string) string {
	if level > 6 {
		return "**" + text + "**\n\n"
	}
	return strings.Repeat("#", level) + " " + text + "\n\n"
}

func isBlock(s string) bool { return strings.Contains(s, "\n") || strings.Contains(s, "```") }

func scalar(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "yes"
		}
		return "no"
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case []any:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			parts = append(parts, scalar(x))
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		var parts []string
		for _, k := range keyOrder(t, nil) {
			parts = append(parts, humanize(k)+": "+scalar(t[k]))
		}
		return strings.Join(parts, "; ")
	}
	return fmt.Sprint(v)
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "<br>")
}

// renderPlan is the implementation plan's renderer: summary and risks as prose, the resolved decisions with what was
// chosen, the open decisions with their options; anything else generically.
func renderPlan(v any, schema map[string]any, level int) string {
	obj, ok := v.(map[string]any)
	if !ok {
		return renderValue(v, schema, level)
	}
	var b strings.Builder
	for _, k := range []string{"summary", "risks"} {
		if s, ok := obj[k].(string); ok && s != "" {
			b.WriteString(heading(level, humanize(k)) + strings.TrimSpace(demoteHeadings(s, level+1)) + "\n\n")
		}
	}
	if rs, ok := obj["resolved"].([]any); ok && len(rs) > 0 {
		b.WriteString(heading(level, "Decided"))
		for _, e := range rs {
			d, _ := e.(map[string]any)
			fmt.Fprintf(&b, "- **%s** — %s\n  - **Choice:** %s\n", scalar(d["id"]), oneLine(scalar(d["question"])), oneLine(scalar(d["choice"])))
			if n := scalar(d["note"]); n != "" {
				fmt.Fprintf(&b, "  - **Note:** %s\n", oneLine(n))
			}
			if a := scalar(d["appliedIn"]); a != "" {
				fmt.Fprintf(&b, "  - **Applied in:** %s\n", oneLine(a))
			}
		}
		b.WriteString("\n")
	}
	if ds, ok := obj["decisions"].([]any); ok && len(ds) > 0 {
		b.WriteString(heading(level, "Open decisions"))
		for _, e := range ds {
			d, _ := e.(map[string]any)
			req := ""
			if r, _ := d["required"].(bool); r {
				req = " (required)"
			}
			fmt.Fprintf(&b, "- **%s**%s — %s\n", scalar(d["id"]), req, oneLine(scalar(d["question"])))
			if opts, ok := d["options"].([]any); ok {
				for _, o := range opts {
					fmt.Fprintf(&b, "  - %s\n", oneLine(scalar(o)))
				}
			}
			if r := scalar(d["recommendation"]); r != "" {
				fmt.Fprintf(&b, "  - **Recommendation:** %s\n", oneLine(r))
			}
			if r := scalar(d["rationale"]); r != "" {
				fmt.Fprintf(&b, "  - **Rationale:** %s\n", oneLine(r))
			}
		}
		b.WriteString("\n")
	}
	rest := map[string]any{}
	for k, val := range obj {
		switch k {
		case "summary", "risks", "resolved", "decisions":
		default:
			rest[k] = val
		}
	}
	if len(rest) > 0 {
		b.WriteString(renderObject(rest, schema, level))
	}
	return b.String()
}

// renderPRDescription renders the pull request description as its title and the What/Why/How/Tests/Risk sections.
func renderPRDescription(v any, schema map[string]any, level int) string {
	obj, ok := v.(map[string]any)
	if !ok {
		return renderValue(v, schema, level)
	}
	var b strings.Builder
	if t := scalar(obj["title"]); t != "" {
		fmt.Fprintf(&b, "**%s**\n\n", oneLine(t))
	}
	for _, s := range []struct{ key, title string }{
		{"what", "What"}, {"why", "Why"}, {"how", "How"}, {"tests", "Tests"}, {"risk", "Risk"},
		{"additionalContext", "Additional context"},
	} {
		if t := scalar(obj[s.key]); strings.TrimSpace(t) != "" {
			b.WriteString(heading(level, s.title) + strings.TrimSpace(demoteHeadings(t, level+1)) + "\n\n")
		}
	}
	return b.String()
}
