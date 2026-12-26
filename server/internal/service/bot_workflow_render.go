package service

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// botWorkflowRenderContext carries all values addressable from templates and
// branch conditions inside a workflow/skill execution.
type botWorkflowRenderContext struct {
	auto        store.BotAutomation
	in          TriggerBotAutomationInput
	input       map[string]any
	steps       map[string]map[string]any
	outputs     map[string]any
	result      any
	prefix      string
	workflowID  int64
	workflowKey string
}

var templatePattern = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)
var soleTemplatePattern = regexp.MustCompile(`^\{\{\s*([^{}]+?)\s*\}\}$`)

func (c *botWorkflowRenderContext) lookupString(path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, false
	}
	path = strings.TrimPrefix(path, "$.")
	if path == "$" {
		return map[string]any{"input": c.input, "steps": c.steps, "outputs": c.outputs, "result": c.result}, true
	}
	segments := strings.Split(path, ".")
	head := segments[0]
	rest := strings.Join(segments[1:], ".")
	switch head {
	case "input", "inputs":
		if rest == "" {
			return c.input, c.input != nil
		}
		return lookupNestedValue(c.input, rest)
	case "payload":
		return lookupNestedValue(c.in.EventPayload, rest)
	case "event":
		m := map[string]any{"kind": c.in.EventKind, "source_ref": c.in.EventSourceRef}
		if rest == "" {
			return m, true
		}
		return lookupNestedValue(m, rest)
	case "automation":
		m := map[string]any{"name": c.auto.Name, "id": c.auto.ID}
		if rest == "" {
			return m, true
		}
		return lookupNestedValue(m, rest)
	case "trigger":
		m := map[string]any{"type": c.in.TriggerType, "ref": c.in.TriggerRef}
		if rest == "" {
			return m, true
		}
		return lookupNestedValue(m, rest)
	case "outputs":
		if rest == "" {
			return c.outputs, c.outputs != nil
		}
		return lookupNestedValue(c.outputs, rest)
	case "result", "output":
		if rest == "" {
			return c.result, c.result != nil
		}
		return lookupNestedValue(c.result, rest)
	case "workflow":
		m := map[string]any{"id": c.workflowID, "key": c.workflowKey}
		if rest == "" {
			return m, true
		}
		return lookupNestedValue(m, rest)
	case "steps":
		if rest == "" {
			return c.steps, true
		}
		return c.lookupSteps(rest)
	}
	return nil, false
}

func (c *botWorkflowRenderContext) lookupSteps(rest string) (any, bool) {
	if len(c.steps) == 0 {
		return nil, false
	}
	// Try the longest matching step key, preferring keys in the current
	// nested namespace when the template uses a local step id.
	type candidate struct {
		key   string
		local string
	}
	var candidates []candidate
	for key := range c.steps {
		candidates = append(candidates, candidate{key: key, local: key})
		if c.prefix != "" && strings.HasPrefix(key, c.prefix) {
			local := strings.TrimPrefix(key, c.prefix)
			candidates = append(candidates, candidate{key: key, local: local})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return len(candidates[i].local) > len(candidates[j].local)
	})
	for _, cand := range candidates {
		if rest == cand.local {
			return c.steps[cand.key], true
		}
		if strings.HasPrefix(rest, cand.local+".") {
			sub := strings.TrimPrefix(rest, cand.local+".")
			val, ok := lookupNestedValue(c.steps[cand.key], sub)
			if ok {
				return val, true
			}
		}
	}
	return nil, false
}

func lookupNestedValue(root any, path string) (any, bool) {
	if path == "" {
		return root, root != nil
	}
	cur := root
	for _, seg := range strings.Split(path, ".") {
		if seg == "" {
			continue
		}
		switch t := cur.(type) {
		case map[string]any:
			v, ok := t[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case map[string]string:
			v, ok := t[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(t) {
				return nil, false
			}
			cur = t[idx]
		default:
			// Support struct-free JSON round-trip for arbitrary typed maps.
			if b, err := json.Marshal(cur); err == nil {
				var decoded any
				if json.Unmarshal(b, &decoded) == nil {
					if m, ok := decoded.(map[string]any); ok {
						v, ok := m[seg]
						if !ok {
							return nil, false
						}
						cur = v
						continue
					}
				}
			}
			return nil, false
		}
	}
	return cur, true
}

// renderBotWorkflowTemplateString resolves {{path}} placeholders. Unknown
// placeholders are left untouched so existing automation templates keep their
// previous behavior.
func renderBotWorkflowTemplateString(tmpl string, ctx *botWorkflowRenderContext) string {
	if !strings.Contains(tmpl, "{{") {
		return tmpl
	}
	return templatePattern.ReplaceAllStringFunc(tmpl, func(match string) string {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}"))
		if ctx == nil {
			return match
		}
		if v, ok := ctx.lookupString(inner); ok {
			return stringifyAutomationInputValue(v)
		}
		return match
	})
}

// renderBotWorkflowTemplateValue renders templates recursively while keeping
// a sole {{path}} placeholder's native type (string, number, object, ...).
func renderBotWorkflowTemplateValue(v any, ctx *botWorkflowRenderContext) any {
	switch t := v.(type) {
	case string:
		trimmed := strings.TrimSpace(t)
		if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") &&
			strings.Count(trimmed, "{{") == 1 && strings.Count(trimmed, "}}") == 1 {
			inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "{{"), "}}"))
			if ctx != nil {
				if val, ok := ctx.lookupString(inner); ok {
					return val
				}
			}
			return t
		}
		return renderBotWorkflowTemplateString(t, ctx)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, child := range t {
			out[k] = renderBotWorkflowTemplateValue(child, ctx)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, child := range t {
			out[i] = renderBotWorkflowTemplateValue(child, ctx)
		}
		return out
	default:
		return v
	}
}

func renderBotWorkflowTemplateMap(m map[string]any, ctx *botWorkflowRenderContext) map[string]any {
	if len(m) == 0 {
		return m
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = renderBotWorkflowTemplateValue(v, ctx)
	}
	return out
}

// renderBotWorkflowCondition evaluates a workflow `when` or branch condition.
func renderBotWorkflowCondition(expr string, ctx *botWorkflowRenderContext) (bool, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" || expr == "true" {
		return true, nil
	}
	if expr == "false" {
		return false, nil
	}
	// A sole {{path}} placeholder evaluates the raw resolved value.
	if strings.HasPrefix(expr, "{{") && strings.HasSuffix(expr, "}}") &&
		strings.Count(expr, "{{") == 1 && strings.Count(expr, "}}") == 1 {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(expr, "{{"), "}}"))
		if ctx == nil {
			return false, nil
		}
		v, ok := ctx.lookupString(inner)
		if !ok {
			return false, nil
		}
		return botWorkflowTruthy(v), nil
	}
	if strings.Contains(expr, "{{") {
		expr = renderBotWorkflowTemplateString(expr, ctx)
	}
	lookup := func(path string) (any, bool) {
		if ctx == nil {
			return nil, false
		}
		return ctx.lookupString(path)
	}
	p := &botConditionParser{tokens: botConditionTokenize(expr), lookup: lookup}
	val, err := p.parseOr()
	if err != nil {
		return false, err
	}
	if p.peek().kind != condTokEOF {
		return false, fmt.Errorf("%w: unexpected token %q in condition %q", ErrBotWorkflowInvalid, p.peek().text, expr)
	}
	return botWorkflowTruthy(val), nil
}

func botWorkflowTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		if s == "" || s == "false" || s == "0" || s == "null" || s == "no" {
			return false
		}
		return true
	case float64:
		return t != 0
	case float32:
		return t != 0
	case int:
		return t != 0
	case int64:
		return t != 0
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	default:
		return true
	}
}

type condTokenKind int

const (
	condTokEOF condTokenKind = iota
	condTokIdent
	condTokString
	condTokNumber
	condTokOp
	condTokLParen
	condTokRParen
)

type condToken struct {
	kind condTokenKind
	text string
}

func botConditionTokenize(s string) []condToken {
	var tokens []condToken
	i := 0
	for i < len(s) {
		c := s[i]
		if unicode.IsSpace(rune(c)) {
			i++
			continue
		}
		switch c {
		case '(':
			tokens = append(tokens, condToken{kind: condTokLParen, text: "("})
			i++
			continue
		case ')':
			tokens = append(tokens, condToken{kind: condTokRParen, text: ")"})
			i++
			continue
		case '"', '\'':
			quote := c
			i++
			var b strings.Builder
			for i < len(s) && s[i] != quote {
				if s[i] == '\\' && i+1 < len(s) {
					i++
					switch s[i] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte(s[i])
					}
					i++
					continue
				}
				b.WriteByte(s[i])
				i++
			}
			if i < len(s) {
				i++
			}
			tokens = append(tokens, condToken{kind: condTokString, text: b.String()})
			continue
		}
		if c == '&' || c == '|' {
			if i+1 < len(s) && s[i+1] == c {
				tokens = append(tokens, condToken{kind: condTokOp, text: string([]byte{c, c})})
				i += 2
				continue
			}
		}
		if c == '=' || c == '!' || c == '>' || c == '<' {
			if i+1 < len(s) && s[i+1] == '=' {
				tokens = append(tokens, condToken{kind: condTokOp, text: s[i : i+2]})
				i += 2
				continue
			}
			if c == '=' {
				i++
				continue
			}
			tokens = append(tokens, condToken{kind: condTokOp, text: string(c)})
			i++
			continue
		}
		if (c >= '0' && c <= '9') || (c == '-' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9') {
			start := i
			i++
			for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
				i++
			}
			tokens = append(tokens, condToken{kind: condTokNumber, text: s[start:i]})
			continue
		}
		if isCondIdentByte(c) {
			start := i
			i++
			for i < len(s) && (isCondIdentByte(s[i]) || s[i] == '-') {
				i++
			}
			tokens = append(tokens, condToken{kind: condTokIdent, text: s[start:i]})
			continue
		}
		i++
	}
	tokens = append(tokens, condToken{kind: condTokEOF})
	return tokens
}

func isCondIdentByte(c byte) bool {
	return c == '_' || c == '$' || c == '.' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

type botConditionParser struct {
	tokens []condToken
	pos    int
	lookup func(string) (any, bool)
}

func (p *botConditionParser) peek() condToken {
	if p.pos >= len(p.tokens) {
		return condToken{kind: condTokEOF}
	}
	return p.tokens[p.pos]
}

func (p *botConditionParser) next() condToken {
	t := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return t
}

func (p *botConditionParser) parseOr() (any, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.kind == condTokOp && t.text == "||" {
			p.next()
		} else if t.kind == condTokIdent && strings.EqualFold(t.text, "or") {
			p.next()
		} else {
			break
		}
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = botWorkflowTruthy(left) || botWorkflowTruthy(right)
	}
	return left, nil
}

func (p *botConditionParser) parseAnd() (any, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.kind == condTokOp && t.text == "&&" {
			p.next()
		} else if t.kind == condTokIdent && strings.EqualFold(t.text, "and") {
			p.next()
		} else {
			break
		}
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = botWorkflowTruthy(left) && botWorkflowTruthy(right)
	}
	return left, nil
}

func (p *botConditionParser) parseNot() (any, error) {
	t := p.peek()
	if (t.kind == condTokOp && t.text == "!") || (t.kind == condTokIdent && strings.EqualFold(t.text, "not")) {
		p.next()
		v, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return !botWorkflowTruthy(v), nil
	}
	return p.parseComparison()
}

func (p *botConditionParser) parseComparison() (any, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	t := p.peek()
	op := ""
	if t.kind == condTokOp {
		switch t.text {
		case "==", "!=", ">", ">=", "<", "<=":
			op = t.text
		}
	} else if t.kind == condTokIdent {
		for _, word := range []string{"contains", "in", "startswith", "endswith", "matches"} {
			if strings.EqualFold(t.text, word) {
				op = word
				break
			}
		}
	}
	if op == "" {
		return left, nil
	}
	p.next()
	right, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	return botConditionCompare(op, left, right), nil
}

func (p *botConditionParser) parsePrimary() (any, error) {
	t := p.peek()
	switch t.kind {
	case condTokLParen:
		p.next()
		v, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != condTokRParen {
			return nil, fmt.Errorf("%w: missing closing parenthesis in condition", ErrBotWorkflowInvalid)
		}
		p.next()
		return v, nil
	case condTokString:
		p.next()
		return t.text, nil
	case condTokNumber:
		p.next()
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	case condTokIdent:
		p.next()
		text := t.text
		switch strings.ToLower(text) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null", "nil":
			return nil, nil
		}
		if p.lookup != nil {
			if v, ok := p.lookup(text); ok {
				return v, nil
			}
		}
		return text, nil
	case condTokEOF:
		return nil, nil
	default:
		p.next()
		return nil, nil
	}
}

func botConditionCompare(op string, left, right any) any {
	switch op {
	case "==":
		return botConditionEqual(left, right)
	case "!=":
		return !botConditionEqual(left, right)
	case ">", ">=", "<", "<=":
		lf, lok := botConditionNumber(left)
		rf, rok := botConditionNumber(right)
		if lok && rok {
			switch op {
			case ">":
				return lf > rf
			case ">=":
				return lf >= rf
			case "<":
				return lf < rf
			case "<=":
				return lf <= rf
			}
		}
		ls, rs := stringifyAutomationInputValue(left), stringifyAutomationInputValue(right)
		switch op {
		case ">":
			return ls > rs
		case ">=":
			return ls >= rs
		case "<":
			return ls < rs
		case "<=":
			return ls <= rs
		}
	case "contains":
		switch t := left.(type) {
		case string:
			return strings.Contains(t, stringifyAutomationInputValue(right))
		case []any:
			for _, item := range t {
				if botConditionEqual(item, right) {
					return true
				}
			}
			return false
		case map[string]any:
			_, ok := t[stringifyAutomationInputValue(right)]
			return ok
		}
		return false
	case "in":
		switch t := right.(type) {
		case string:
			return strings.Contains(t, stringifyAutomationInputValue(left))
		case []any:
			for _, item := range t {
				if botConditionEqual(item, left) {
					return true
				}
			}
			return false
		case map[string]any:
			_, ok := t[stringifyAutomationInputValue(left)]
			return ok
		}
		return false
	case "startswith":
		return strings.HasPrefix(stringifyAutomationInputValue(left), stringifyAutomationInputValue(right))
	case "endswith":
		return strings.HasSuffix(stringifyAutomationInputValue(left), stringifyAutomationInputValue(right))
	case "matches":
		return strings.Contains(stringifyAutomationInputValue(left), stringifyAutomationInputValue(right))
	}
	return false
}

func botConditionNumber(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}

func botConditionEqual(left, right any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	if lf, lok := botConditionNumber(left); lok {
		if rf, rok := botConditionNumber(right); rok {
			return lf == rf
		}
	}
	if lb, ok := left.(bool); ok {
		if rb, ok := right.(bool); ok {
			return lb == rb
		}
		return strings.EqualFold(stringifyAutomationInputValue(right), strconv.FormatBool(lb))
	}
	if rb, ok := right.(bool); ok {
		return strings.EqualFold(stringifyAutomationInputValue(left), strconv.FormatBool(rb))
	}
	if ls, ok := left.(string); ok {
		if rs, ok := right.(string); ok {
			return ls == rs
		}
	}
	return reflect.DeepEqual(left, right) ||
		stringifyAutomationInputValue(left) == stringifyAutomationInputValue(right)
}
