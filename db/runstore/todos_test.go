package runstore

import (
	"reflect"
	"testing"
)

func TestParseTodoWriteInput(t *testing.T) {
	cases := []struct {
		name   string
		detail string
		want   []TodoItem
		ok     bool
	}{
		{
			name:   "valid list with status normalization",
			detail: `{"todos":[{"content":"  Inspect repo  ","status":"IN_PROGRESS"},{"content":"Write tests","status":"completed"},{"content":"Summarize","status":""},{"content":"   ","status":"pending"}]}`,
			want: []TodoItem{
				{Content: "Inspect repo", Status: "in_progress"},
				{Content: "Write tests", Status: "completed"},
				{Content: "Summarize", Status: "pending"},
			},
			ok: true,
		},
		{
			name:   "explicit empty list",
			detail: `{"todos":[]}`,
			want:   []TodoItem{},
			ok:     true,
		},
		{
			name:   "missing todos key",
			detail: `{}`,
			want:   nil,
			ok:     false,
		},
		{
			name:   "null todos field",
			detail: `{"todos":null}`,
			want:   nil,
			ok:     false,
		},
		{
			name:   "malformed json",
			detail: `{"todos":[`,
			want:   nil,
			ok:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseTodoWriteInput(tc.detail)
			if ok != tc.ok {
				t.Fatalf("ParseTodoWriteInput(%q) ok = %v, want %v", tc.detail, ok, tc.ok)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseTodoWriteInput(%q) = %#v, want %#v", tc.detail, got, tc.want)
			}
		})
	}
}
