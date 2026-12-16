package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMemoryFailureReason(t *testing.T) {
	input := memoryInput{New: []memoryLine{{"1", "client", "secret", time.Now()}}}
	change := memoryChange{"Branch", "secret", "1"}
	for code, patch := range map[string]memoryPatch{
		"clear_invalid":   {Clear: []string{"secret"}},
		"source_invalid":  {Set: []memoryChange{{"Branch", "secret", "secret"}}},
		"field_invalid":   {Set: []memoryChange{{"secret", "secret", "1"}}},
		"field_duplicate": {Set: []memoryChange{change, change}},
		"empty":           {Set: []memoryChange{{"Branch", " ", "1"}}},
		"contact":         {Set: []memoryChange{{"Branch", "[phone]", "1"}}},
		"too_long":        {Set: []memoryChange{{"Branch", strings.Repeat("secret", activeSpecBundle.modelLimits.MemoryValueCharacters+1), "1"}}},
	} {
		_, err := applyMemoryPatch(input, patch)
		if !errors.Is(err, errStructuredModelReply) {
			t.Fatalf("%s: %v", code, err)
		}
		if reason := memoryFailureReason(err); !strings.Contains(reason, code) || strings.Contains(reason, "secret") {
			t.Fatalf("%s: %s", code, reason)
		}
	}
	if reason := memoryFailureReason(memoryFailure{"model_request", context.Canceled}); !strings.Contains(reason, "запрос отменён") {
		t.Fatal(reason)
	}
}
