package clientannotations

import "testing"

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		key   string
		valid bool
	}{
		{"build.shipwright.io/referenced.secret", true},
		{"studio.rcs.dana.io/description", true},
		{"other.example/annotation", false},
		{"studio.rcs.dana.io/bad key", false},
	} {
		if got := Validate(map[string]string{tc.key: "a value with spaces"}); (got == nil) != tc.valid {
			t.Errorf("Validate(%q) = %v", tc.key, got)
		}
	}
}

func TestApply(t *testing.T) {
	current := map[string]string{"other.example/key": "external", shipwrightSecret: "true"}
	if got := Apply(current, nil); got[shipwrightSecret] != "true" {
		t.Fatal("omission lost annotation")
	}
	got := Apply(current, map[string]string{})
	if len(got) != 1 || got["other.example/key"] != "external" {
		t.Fatalf("clear = %v", got)
	}
	if current[shipwrightSecret] != "true" {
		t.Fatal("mutated original")
	}
}
