package repository

import (
	"strings"
	"testing"
)

func TestUserWhereNicknameIncludesRemark(t *testing.T) {
	where, args := userWhere("哈哈2.1", "nickname", "")
	if len(args) != 1 || args[0] != "%哈哈2.1%" {
		t.Fatalf("args = %#v", args)
	}
	for _, part := range []string{"u.nickname ILIKE $1", "friendships f", "f.remark ILIKE $1"} {
		if !strings.Contains(where, part) {
			t.Fatalf("where = %s, missing %s", where, part)
		}
	}
	if strings.Contains(where, "u.public_id") || strings.Contains(where, "u.id::text") {
		t.Fatalf("nickname search should not match id columns: %s", where)
	}
}

func TestUserWherePublicIDIsChatNumberOnly(t *testing.T) {
	where, args := userWhere("chat10001", "publicId", "banned")
	if len(args) != 2 || args[0] != "%chat10001%" || args[1] != "banned" {
		t.Fatalf("args = %#v", args)
	}
	if !strings.Contains(where, "u.public_id ILIKE $1") || !strings.Contains(where, "u.status=$2") {
		t.Fatalf("where = %s", where)
	}
	if strings.Contains(where, "u.nickname") || strings.Contains(where, "friendships") {
		t.Fatalf("public id search should not match nickname: %s", where)
	}
}
