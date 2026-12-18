package jsonx

import (
	"bytes"
	"fmt"
	"sync"
	"testing"
)

func TestMarshal(t *testing.T) {
	tests := []struct {
		name    string
		v       any
		want    []byte
		wantErr bool
	}{
		{ //nolint:exhaustruct
			name: "no html escape",
			v:    map[string]string{"html": "<script>alert(1)</script> & foo"},
			want: []byte(`{"html":"<script>alert(1)</script> & foo"}`),
		},
		{ //nolint:exhaustruct
			name: "unicode preserved",
			v:    map[string]string{"text": "你好世界"},
			want: []byte(`{"text":"你好世界"}`),
		},
		{ //nolint:exhaustruct
			name: "simple string",
			v:    "test",
			want: []byte(`"test"`),
		},
		{
			name: "nil",
			v:    nil,
			want: []byte(`null`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Marshal(tt.v)
			if (err != nil) != tt.wantErr {
				t.Errorf("Marshal() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("Marshal() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestMarshalSSEData(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want []byte
	}{
		{
			name: "no html escape",
			v:    map[string]string{"html": "<script>alert(1)</script> & foo"},
			want: []byte("data: {\"html\":\"<script>alert(1)</script> & foo\"}\n\n"),
		},
		{
			name: "unicode preserved",
			v:    map[string]string{"text": "你好世界"},
			want: []byte("data: {\"text\":\"你好世界\"}\n\n"),
		},
		{
			name: "nil value",
			v:    nil,
			want: []byte("data: null\n\n"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarshalSSEData(tc.v)
			if err != nil {
				t.Fatalf("MarshalSSEData() error = %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("MarshalSSEData() = %q, want %q", got, tc.want)
			}
			// 修改返回切片不应污染后续复用缓冲区的编码结果。
			for i := range got {
				got[i] = 'X'
			}
		})
	}

	if _, err := MarshalSSEData(make(chan int)); err == nil {
		t.Fatal("MarshalSSEData(chan) expected error, got nil")
	}

	// 高并发调用应完全隔离，无数据竞争或缓冲区串味。
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 100 {
				want := fmt.Sprintf("data: {\"g\":%d,\"i\":%d}\n\n", id, i)
				got, err := MarshalSSEData(struct {
					G int `json:"g"`
					I int `json:"i"`
				}{G: id, I: i})
				if err != nil {
					t.Errorf("concurrent MarshalSSEData error: %v", err)
					return
				}
				if string(got) != want {
					t.Errorf("concurrent MarshalSSEData = %q, want %q", got, want)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestTruthy(t *testing.T) {
	tests := []struct { //nolint:govet
		name string
		v    any
		want bool
	}{
		{"nil", nil, false},
		{"bool true", true, true},
		{"bool false", false, false},
		{"string empty", "", false},
		{"string non-empty", "hello", true},
		{"float64 zero", 0.0, false},
		{"float64 non-zero", 1.5, true},
		{"float64 negative", -1.5, true},
		{"int zero (default true for unhandled)", 0, true}, // Truthy function doesn't specifically handle int
		{"slice empty", []any{}, false},
		{"slice non-empty", []any{1}, true},
		{"map empty", map[string]any{}, false},
		{"map non-empty", map[string]any{"a": 1}, true},
		{"custom struct", struct{}{}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Truthy(tt.v); got != tt.want {
				t.Errorf("Truthy(%v) = %v, want %v", tt.v, got, tt.want)
			}
		})
	}
}
