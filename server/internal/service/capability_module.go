package service

import "encoding/json"

// CapabilityModule describes one installable capability module: the module
// name the server projects into scenes (.mcp.json), its display label, the
// config schema the settings UI renders, and the scenes that ship it.
//
// ConfigSchema is an opaque JSON document with the shape
//
//	{"capabilities":[{"key","label","backends":[{"value","label","fields":[
//	   {"key","label","type"}]}]}]}
//
// consumed verbatim by the settings page (flow E of the video-creation plan);
// the server never interprets it.
type CapabilityModule struct {
	Name         string          `json:"name"`
	DisplayName  string          `json:"display_name"`
	ConfigSchema json.RawMessage `json:"config_schema"`
	Scenes       []string        `json:"scenes"`

	// Runtime availability, additive to the original registry shape. Every
	// known module is still listed when its runtime binary is missing so the
	// settings page can show install guidance instead of hiding the entry.
	Installed     bool   `json:"installed"`
	Available     bool   `json:"available"`
	BinaryFound   bool   `json:"binary_found"`
	MissingReason string `json:"missing_reason,omitempty"`
}

// CapabilityMissingReasonBinaryNotFound is the missing_reason reported when a
// module's runtime executable cannot be located through the standard search
// ladder (same dir as the server binary, bin/, PATH).
const CapabilityMissingReasonBinaryNotFound = "binary_not_found"

// CapabilityModuleBinaryFinder locates the runtime executable backing a
// capability module. Implemented by MCPConfigGenerator (FindVideoMCPBinary);
// an interface so the API layer stays independent of the generator.
type CapabilityModuleBinaryFinder interface {
	FindCapabilityModuleBinary(module string) string
}

// videoGenConfigSchema is the video-gen module's config schema. The backend
// values are the adapter implementation names the module's registry resolves
// at runtime (see the plan's §1.5): openai-compat for tts/image, plus the
// seedance and kling adapters for video. api_key fields carry type "secret"
// so the UI masks them; every field maps to one extra_config key (or one of
// the canonical base_url / api_key columns).
const videoGenConfigSchema = `{
  "capabilities": [
    {
      "key": "tts",
      "label": "配音",
      "backends": [
        {
          "value": "openai-compat",
          "label": "OpenAI 兼容",
          "fields": [
            {"key": "base_url", "label": "Base URL", "type": "string"},
            {"key": "api_key", "label": "API Key", "type": "secret"},
            {"key": "model", "label": "模型", "type": "string"}
          ]
        }
      ]
    },
    {
      "key": "image",
      "label": "图像",
      "backends": [
        {
          "value": "openai-compat",
          "label": "OpenAI 兼容",
          "fields": [
            {"key": "base_url", "label": "Base URL", "type": "string"},
            {"key": "api_key", "label": "API Key", "type": "secret"},
            {"key": "model", "label": "模型", "type": "string"}
          ]
        }
      ]
    },
    {
      "key": "video",
      "label": "视频",
      "backends": [
        {
          "value": "seedance",
          "label": "Seedance（豆包）",
          "fields": [
            {"key": "base_url", "label": "Base URL", "type": "string"},
            {"key": "api_key", "label": "API Key", "type": "secret"},
            {"key": "model", "label": "模型", "type": "string"}
          ]
        },
        {
          "value": "kling",
          "label": "可灵 Kling",
          "fields": [
            {"key": "base_url", "label": "Base URL", "type": "string"},
            {"key": "api_key", "label": "API Key", "type": "secret"},
            {"key": "model", "label": "模型", "type": "string"}
          ]
        }
      ]
    }
  ]
}`

// videoGenModule is the only capability module this wave ships.
var videoGenModule = CapabilityModule{
	Name:         "video-gen",
	DisplayName:  "视频创作",
	ConfigSchema: json.RawMessage(videoGenConfigSchema),
	Scenes:       []string{"media-studio"},
}

// ListCapabilityModules returns the capability modules this build knows about.
// The registry is a static in-process list — modules are compiled in, not
// registered at runtime — so the list endpoint needs no DB access. Availability
// defaults to installed; use ListCapabilityModulesWithFinder to probe the host.
func ListCapabilityModules() []CapabilityModule {
	m := videoGenModule
	m.Installed = true
	m.Available = true
	m.BinaryFound = true
	return []CapabilityModule{m}
}

// ListCapabilityModulesWithFinder returns every known module with its runtime
// binary probed through finder. A missing binary marks the module unavailable
// (Installed/Available/BinaryFound false, MissingReason binary_not_found) but
// keeps it in the list. A nil finder preserves the static installed default.
func ListCapabilityModulesWithFinder(finder CapabilityModuleBinaryFinder) []CapabilityModule {
	modules := ListCapabilityModules()
	if finder == nil {
		return modules
	}
	for i := range modules {
		if finder.FindCapabilityModuleBinary(modules[i].Name) != "" {
			continue
		}
		modules[i].Installed = false
		modules[i].Available = false
		modules[i].BinaryFound = false
		modules[i].MissingReason = CapabilityMissingReasonBinaryNotFound
	}
	return modules
}
