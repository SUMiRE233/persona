package prompts

import (
	"encoding/json"
	"testing"
)

// TestScheduleToolsExposeDeliveryAnchor pins the model-facing contract for the optional Feishu thread
// delivery anchor (#25018, follow-up to #17139): the scheduling tool handlers already parse `delivery`,
// but the JSON schemas rendered from mcp/schedule/*.md must advertise it so the model can pass it.
func TestScheduleToolsExposeDeliveryAnchor(t *testing.T) {
	for _, name := range []string{"schedule_followup", "schedule_routine"} {
		tool := Tool(name)
		var schema map[string]any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("%s: schema: %v", name, err)
		}
		if schema["type"] != "object" {
			t.Fatalf("%s: root type = %v, want object", name, schema["type"])
		}
		props, _ := schema["properties"].(map[string]any)
		delivery, ok := props["delivery"].(map[string]any)
		if !ok {
			t.Fatalf("%s: input schema does not expose delivery: %s", name, tool.InputSchema)
		}
		if delivery["type"] != "object" {
			t.Fatalf("%s: delivery type = %v, want object", name, delivery["type"])
		}
		required := map[string]bool{}
		for _, r := range delivery["required"].([]any) {
			required[r.(string)] = true
		}
		dprops, _ := delivery["properties"].(map[string]any)
		for _, field := range []string{"channel", "chat_id", "thread_id"} {
			if !required[field] {
				t.Errorf("%s: delivery.required missing %q (got %v)", name, field, delivery["required"])
			}
			prop, ok := dprops[field].(map[string]any)
			if !ok {
				t.Errorf("%s: delivery.properties missing %q", name, field)
				continue
			}
			if prop["type"] != "string" {
				t.Errorf("%s: delivery.%s type = %v, want string", name, field, prop["type"])
			}
		}
		channel, _ := dprops["channel"].(map[string]any)
		enum, _ := channel["enum"].([]any)
		if len(enum) != 1 || enum[0] != "feishu" {
			t.Errorf("%s: delivery.channel enum = %v, want [feishu]", name, channel["enum"])
		}
		// The localized renders keep the same schema contract (descriptions are the only localized part).
		for _, lang := range []string{"en", "ja", "zh-Hans"} {
			localized := Tool(name, lang)
			var got map[string]any
			if err := json.Unmarshal(localized.InputSchema, &got); err != nil {
				t.Fatalf("%s/%s: schema: %v", name, lang, err)
			}
			lprops, _ := got["properties"].(map[string]any)
			if _, ok := lprops["delivery"]; !ok {
				t.Errorf("%s/%s: localized schema lost delivery", name, lang)
			}
		}
	}
}
