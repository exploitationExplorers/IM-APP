package repository

import "testing"

func TestCollapseGroupMemberNamesCapsGroupsAndNames(t *testing.T) {
	rows := []groupMemberNameRow{
		{ID: "a", Name: "甲", Member: "张鑫"},
		{ID: "a", Name: "甲", Member: "张鑫"},
		{ID: "a", Name: "甲", Member: "王鑫"},
		{ID: "a", Name: "甲", Member: "李鑫"},
		{ID: "c", Name: "丙", Member: "鑫源"},
		{ID: "d", Name: "鑫运阁", Member: ""},
		{ID: "e", Name: "超出", Member: "再鑫"},
	}
	items := collapseGroupMemberNames(rows, 3, 2)
	if len(items) != 3 {
		t.Fatalf("groups = %d", len(items))
	}
	if items[0].ID != "a" || len(items[0].Members) != 2 || items[0].Members[0] != "张鑫" || items[0].Members[1] != "王鑫" {
		t.Fatalf("first group = %+v", items[0])
	}
	if items[1].ID != "c" || len(items[1].Members) != 1 {
		t.Fatalf("second group = %+v", items[1])
	}
	if items[2].ID != "d" || len(items[2].Members) != 0 {
		t.Fatalf("name-only group = %+v", items[2])
	}
}
