package config

import (
	"reflect"
	"testing"
)

func TestCleanLanes(t *testing.T) {
	got := cleanLanes([]string{" 5 ", "", "*", "! 3", "!3", "!", "5"})
	want := []string{"5", "*", "!3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cleanLanes = %q, want %q", got, want)
	}
	if got := cleanLanes(nil); got == nil {
		t.Fatal("cleanLanes(nil) is nil; the column is not null")
	}
}
