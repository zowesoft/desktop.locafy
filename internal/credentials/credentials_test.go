package credentials

import "testing"

func TestCheckNameRefusesAPathOrAnEmptyName(t *testing.T) {
	for _, name := range []string{"", "assistant/key", "assistant key", "..", "key\x00"} {
		if err := checkName(name); err == nil {
			t.Fatalf("checkName(%q) = nil, want a refusal", name)
		}
	}
	if err := checkName(AssistantKey("anthropic")); err != nil {
		t.Fatalf("checkName(assistant key) = %v, want it accepted", err)
	}
}

func TestAssistantKeyNamesTheProvider(t *testing.T) {
	if got := AssistantKey("openai"); got != "assistant.key.openai" {
		t.Fatalf("AssistantKey = %q", got)
	}
}
