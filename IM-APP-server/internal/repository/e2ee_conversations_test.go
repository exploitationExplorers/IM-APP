package repository

import (
	"sort"
	"strings"
	"testing"
)

func TestE2EEConversationIDMatchesOpenIMSort(t *testing.T) {
	pairs := [][2]string{
		{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"},
		{"11111111-ffff-4000-8000-000000000000", "11111112-0000-4000-8000-000000000000"},
		{"aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", "00000000-0000-4000-8000-000000000001"},
	}
	for _, pair := range pairs {
		want := openIMC2CID(pair[0], pair[1])
		if got := e2eeConversationID(pair[0], pair[1]); got != want {
			t.Fatalf("e2eeConversationID(%s,%s)=%s want %s", pair[0], pair[1], got, want)
		}
		if got := e2eeConversationID(pair[1], pair[0]); got != want {
			t.Fatalf("argument order changed conversation id: %s", got)
		}
	}
}

func openIMC2CID(a, b string) string {
	ids := []string{strings.ReplaceAll(a, "-", ""), strings.ReplaceAll(b, "-", "")}
	sort.Strings(ids)
	return "si_" + ids[0] + "_" + ids[1]
}
