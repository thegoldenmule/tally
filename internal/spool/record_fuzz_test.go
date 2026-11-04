package spool

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// FuzzParse feeds arbitrary bytes to Parse: it must never panic, a record it
// accepts must validate, and re-encoding an accepted record must be stable.
func FuzzParse(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "fixtures", "hooks", "spool", "*.json"))
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"spool_v":1} {"spool_v":1}`))
	f.Add([]byte(`{"spool_v":1,"id":"01M6GZ13DKFBR0HNNFAZD72528","unknown":1}`))
	f.Add([]byte(`{"spool_v":99,"payload":null}`))
	f.Add([]byte("\xff\xfe{"))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := Parse(data)
		if err != nil {
			if r != nil {
				t.Fatal("record returned with error")
			}
			return
		}
		if err := r.Validate(); err != nil {
			t.Fatalf("accepted record fails Validate: %v", err)
		}
		_, _ = r.Header()
		b1, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal accepted record: %v", err)
		}
		r2, err := Parse(b1)
		if err != nil {
			t.Fatalf("re-parse of own output: %v\n%s", err, b1)
		}
		b2, err := json.Marshal(r2)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b1, b2) {
			t.Fatalf("round trip unstable:\n%s\n%s", b1, b2)
		}
	})
}
