package telemetry

import "testing"

func TestDecodeValid(t *testing.T) {
	b, err := Decode([]byte(`{"d":"dev-1","s":7,"m":[
		{"n":"temperature","v":23.4,"t":"2026-11-28T10:00:00Z"},
		{"n":"pump_on","vb":true,"t":"2026-11-28T10:00:00Z"},
		{"n":"status","vs":"ok","t":"2026-11-28T10:00:00Z"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Kind{KindNumber, KindBool, KindText}
	for i, s := range b.Samples {
		if s.Kind() != want[i] {
			t.Errorf("sample %d kind %s, want %s", i, s.Kind(), want[i])
		}
	}
}

func TestDecodeInvalid(t *testing.T) {
	cases := map[string]string{
		"no device":   `{"s":1,"m":[{"n":"x","v":1,"t":"2026-11-28T10:00:00Z"}]}`,
		"zero seq":    `{"d":"a","s":0,"m":[{"n":"x","v":1,"t":"2026-11-28T10:00:00Z"}]}`,
		"bad name":    `{"d":"a","s":1,"m":[{"n":"1x","v":1,"t":"2026-11-28T10:00:00Z"}]}`,
		"two values":  `{"d":"a","s":1,"m":[{"n":"x","v":1,"vs":"a","t":"2026-11-28T10:00:00Z"}]}`,
		"no time":     `{"d":"a","s":1,"m":[{"n":"x","v":1}]}`,
		"empty batch": `{"d":"a","s":1,"m":[]}`,
	}
	for name, in := range cases {
		if _, err := Decode([]byte(in)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
