package dsh

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// ModelConfigID is the ACP config-option id that selects the active model
// (design §3.2). DSH reports the selectable models in the `configOptions`
// array returned by `session/new` / `session/resume`.
const ModelConfigID = "model"

// ReasoningEffortConfigID is the ACP config-option id DSH uses for thinking
// effort (design §3.2).
const ReasoningEffortConfigID = "reasoning_effort"

// ConfigOption is one entry of DSH's `configOptions` array.
//
// The `model` option is the only one niuniu drives today; other options (for
// example `reasoning_effort`) are read-only for display in this first release
// (design §3.2).
type ConfigOption struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Category     string `json:"category,omitempty"`
	Description  string `json:"description,omitempty"`
	Type         string `json:"type,omitempty"`
	CurrentValue string `json:"currentValue,omitempty"`
	// Options is the selectable value list. This is the field DSH's ACP
	// `configOptions` actually uses (a `values` array is NOT emitted).
	Options []ConfigValue `json:"options"`
}

// ConfigValue is one selectable value of a ConfigOption. For the `model`
// option DSH hands back an opaque string whose (documented) shape is
// `["provider-id","model-id"]` — for example `["niuniu-p13","glm-5.1"]`.
type ConfigValue struct {
	Value       string `json:"value"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	// Group/Options describe the nested shape DSH uses for the `model` option:
	// each top-level entry is a provider group carrying its own model options.
	Group   string        `json:"group,omitempty"`
	Options []ConfigValue `json:"options,omitempty"`
}

// values flattens a select option's provider groups into selectable entries.
// reasoning_effort options are already flat.
func (o ConfigOption) values() []ConfigValue {
	out := make([]ConfigValue, 0, len(o.Options))
	var walk func([]ConfigValue)
	walk = func(values []ConfigValue) {
		for _, v := range values {
			if len(v.Options) > 0 {
				walk(v.Options)
				continue
			}
			out = append(out, v)
		}
	}
	walk(o.Options)
	return out
}

// ModelOptionValue renders the exact opaque value DSH uses for a
// provider/model pair. json.Marshal is used instead of string formatting so
// model ids containing quotes, backslashes, slashes or non-ASCII characters
// still match DSH's encoded value byte for byte.
func ModelOptionValue(providerID int64, modelID string) string {
	return ModelOptionValueForRoute(ProviderTag(providerID), modelID)
}

// ModelOptionValueForRoute is ModelOptionValue for a DSH route name. Routes are
// not always niuniu-p<id>: an official DeepSeek session uses llm-deepseek's
// "deepseek-official" (and may fall back to "deepseek-account").
func ModelOptionValueForRoute(route, modelID string) string {
	encoded, _ := json.Marshal([]string{route, modelID})
	return string(encoded)
}

// ProviderTag is the provider half of a DSH model option value.
func ProviderTag(providerID int64) string {
	return "niuniu-p" + strconv.FormatInt(providerID, 10)
}

// SelectModelOption finds the `model` option value that exactly matches
// providerID + modelID. It never guesses: an empty result with ok=false means
// the session did not offer that pairing.
//
// Matching is exact on BOTH halves. The fast path compares against the
// canonical value; a value that decodes to the same two-element array is also
// accepted (DSH may re-encode the opaque value with different whitespace). The
// original DSH value is always returned so it can be echoed verbatim to
// `session/set_config_option`.
func SelectModelOption(options []ConfigOption, providerID int64, modelID string) (string, bool) {
	return SelectModelOptionByRoute(options, ProviderTag(providerID), modelID)
}

// SelectModelOptionByRoute is SelectModelOption for an explicit DSH route name.
func SelectModelOptionByRoute(options []ConfigOption, route, modelID string) (string, bool) {
	route = strings.TrimSpace(route)
	if route == "" || modelID == "" {
		return "", false
	}
	want := ModelOptionValueForRoute(route, modelID)
	for _, opt := range options {
		if opt.ID != ModelConfigID {
			continue
		}
		for _, v := range opt.values() {
			if v.Value == want {
				return v.Value, true
			}
			if optionValueMatches(v.Value, route, modelID) {
				return v.Value, true
			}
		}
	}
	return "", false
}

// SelectOptionValue finds an option value by config id and value/name. DSH
// reports reasoning_effort values as plain strings; matching is
// case-insensitive so "HIGH" from env still selects "high".
func SelectOptionValue(options []ConfigOption, id, want string) (string, bool) {
	want = strings.TrimSpace(want)
	if id == "" || want == "" {
		return "", false
	}
	for _, opt := range options {
		if opt.ID != id {
			continue
		}
		for _, v := range opt.values() {
			if strings.EqualFold(v.Value, want) || strings.EqualFold(v.Name, want) {
				return v.Value, true
			}
		}
	}
	return "", false
}

// optionValueMatches decodes a `["provider","model"]` option value and
// compares both halves exactly.
func optionValueMatches(value, route, modelID string) bool {
	var parts []string
	if err := json.Unmarshal([]byte(value), &parts); err != nil {
		return false
	}
	return len(parts) == 2 && parts[0] == route && parts[1] == modelID
}

// parseConfigOptions decodes a raw `configOptions` payload. An empty payload
// yields no options rather than an error so callers can report a precise
// "session offered none" diagnostic.
func parseConfigOptions(raw json.RawMessage) ([]ConfigOption, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var options []ConfigOption
	if err := json.Unmarshal(raw, &options); err != nil {
		return nil, fmt.Errorf("dsh: decode configOptions: %w", err)
	}
	return options, nil
}

// describeModelOptions renders the offered model values for an error message,
// so a mismatch is actionable instead of mysterious.
func describeModelOptions(options []ConfigOption) string {
	return describeConfigOption(options, ModelConfigID)
}

func describeConfigOption(options []ConfigOption, id string) string {
	for _, opt := range options {
		if opt.ID != id {
			continue
		}
		values := opt.values()
		if len(values) == 0 {
			return "(" + id + " option present but no values)"
		}
		out := ""
		for i, v := range values {
			if i > 0 {
				out += ", "
			}
			out += v.Value
			if v.Name != "" {
				out += " (" + v.Name + ")"
			}
		}
		return out
	}
	return "(no " + id + " config option)"
}
