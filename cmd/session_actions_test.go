package cmd

import (
	"testing"

	"github.com/corymhall/quarry/pkg/session"
)

// TestUniqueSessionReferencesExtendsCollidingUUIDv7Prefixes checks text IDs.
func TestUniqueSessionReferencesExtendsCollidingUUIDv7Prefixes(t *testing.T) {
	summaries := []session.Summary{
		{ID: "019ffc65-f361-7aa7-aeff-7461517f6b6b"},
		{ID: "019ffc65-f35f-7ab4-bc11-7c6616c2ac84"},
		{ID: "019ffc65-f373-7569-8b89-1df71fa95374"},
		{ID: "01a00055-cbbe-78eb-bd80-64e4a6c3fdf0"},
	}

	actual := uniqueSessionReferences(summaries)
	expected := []string{"019ffc65-f36", "019ffc65-f35", "019ffc65-f37", "01a00055"}
	for index := range expected {
		if actual[index] != expected[index] {
			t.Fatalf("reference %d = %q, want %q", index, actual[index], expected[index])
		}
	}
}
