package calsvc_test

import (
	"testing"

	"github.com/thegoldenmule/tally/internal/model"
)

// CCR K-1: allow_private passes through add and patch and is listed.
func TestAllowPrivateThroughAPI(t *testing.T) {
	e := setup(t)
	var src model.CalendarSource
	if code := e.do("POST", "/api/calendars", map[string]any{"kind": "caldav", "display_name": "NAS", "url": "https://nas.example.com/dav/",
		"username": "me", "password": "pw", "allow_private": true}, &src); code != 201 || !src.AllowPrivate {
		t.Fatalf("add: %d %+v", code, src)
	}
	var patched model.CalendarSource
	if code := e.do("PATCH", "/api/calendars/"+src.ID, map[string]any{"display_name": "NAS 2"}, &patched); code != 200 || !patched.AllowPrivate {
		t.Fatalf("a rename keeps it: %d %+v", code, patched)
	}
	patched = model.CalendarSource{}
	if code := e.do("PATCH", "/api/calendars/"+src.ID, map[string]any{"allow_private": false}, &patched); code != 200 || patched.AllowPrivate || patched.DisplayName != "NAS 2" {
		t.Fatalf("turn off: %d %+v", code, patched)
	}
	var list []model.CalendarSource
	e.do("GET", "/api/calendars", nil, &list)
	if len(list) != 1 || list[0].AllowPrivate {
		t.Fatalf("list %+v", list)
	}
}
