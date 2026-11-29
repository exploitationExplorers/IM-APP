package repository

import "testing"

func TestGroupFriendAddAllowed(t *testing.T) {
	if !groupFriendAddAllowed("member", "owner", false) || !groupFriendAddAllowed("member", "admin", false) {
		t.Fatal("member must be able to add the owner and admins while mutual adds are off")
	}
	if groupFriendAddAllowed("member", "member", false) {
		t.Fatal("members must not add each other while mutual adds are off")
	}
	if !groupFriendAddAllowed("member", "member", true) {
		t.Fatal("members can add each other when the group allows it")
	}
	if !groupFriendAddAllowed("owner", "member", false) || !groupFriendAddAllowed("admin", "member", false) {
		t.Fatal("owner and admin can still add ordinary members")
	}
}
