package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func texts(h *history) (list []string) {
	for _, e := range h.Newest() {
		list = append(list, e.Text)
	}
	return list
}

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	h, err := openHistory(path)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want ...string) {
		t.Helper()
		if got := texts(h); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		reopened, err := openHistory(path)
		if err != nil || !reflect.DeepEqual(texts(reopened), want) {
			t.Fatalf("reopened: got %q, %v; want %q", texts(reopened), err, want)
		}
		h = reopened
	}
	for _, s := range []string{"jeden", "dwa\nlinie", "trzy <b>"} {
		if err := h.Add(s, 3); err != nil {
			t.Fatal(err)
		}
	}
	check("trzy <b>", "dwa\nlinie", "jeden")
	if err := h.Add("cztery", 3); err != nil {
		t.Fatal(err)
	}
	check("cztery", "trzy <b>", "dwa\nlinie")
	if err := h.Add("not kept", 0); err != nil {
		t.Fatal(err)
	}
	check("cztery", "trzy <b>", "dwa\nlinie")

	middle := h.Newest()[1]
	if e, err := h.Get(middle.ID); err != nil || e.Text != "trzy <b>" {
		t.Errorf("Get: %+v, %v", e, err)
	}
	if err := h.Delete(middle.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Get(middle.ID); err == nil {
		t.Error("a deleted entry was found")
	}
	check("cztery", "dwa\nlinie")

	// A write that was cut short costs only its own entry.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"id":9,"te`)
	f.Close()
	if err := h.Add("po awarii", 10); err != nil {
		t.Fatal(err)
	}
	check("po awarii", "cztery", "dwa\nlinie")
	if err := h.Clear(); err != nil {
		t.Fatal(err)
	}
	check()
}
