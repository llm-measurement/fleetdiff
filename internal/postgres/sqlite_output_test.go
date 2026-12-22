// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package postgres

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/iotest"
)

func TestSQLiteLimitOutputPreservesCSV(t *testing.T) {
	preamble := fmt.Sprintf("%20s %d\n", "length", maxSQLiteValueBytes)
	row := "request,completion,11,3,14\n"
	for _, tc := range []struct{ name, input, want string }{
		{"silent", row, row},
		{"legacy", preamble + row, row},
		{"empty", "", ""},
		{"status-only", preamble, ""},
		{"not-a-general-filter", preamble + preamble + row, preamble + row},
		{"wrong-limit", strings.Replace(preamble, "1048576", "1048575", 1) + row, strings.Replace(preamble, "1048576", "1048575", 1) + row},
		{"quoted-request", "\"" + preamble + "\",completion,11\n", "\"" + preamble + "\",completion,11\n"},
		{"short", "a,b\n", "a,b\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := copySQLiteRows(&output, iotest.OneByteReader(strings.NewReader(tc.input))); err != nil || output.String() != tc.want {
				t.Fatalf("output=%q error=%v, want %q", output.String(), err, tc.want)
			}
		})
	}
	want := errors.New("read-failed")
	if err := copySQLiteRows(&bytes.Buffer{}, iotest.ErrReader(want)); !errors.Is(err, want) {
		t.Fatal("underlying input error was hidden", err)
	}
}
