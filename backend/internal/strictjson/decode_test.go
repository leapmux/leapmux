package strictjson

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDecodeClosedRecord(t *testing.T) {
	t.Parallel()
	type selection struct {
		WorkerID string
		Enabled  bool `json:"enabled"`
	}
	type request struct {
		Target *selection `json:"target"`
		Count  uint32     `json:"count"`
	}
	var got request
	require.NoError(t, Decode([]byte(`{"count":4294967295,"target":{"enabled":false,"WorkerID":"selected"}}`), &got))
	require.Equal(t, request{Count: 1<<32 - 1, Target: &selection{WorkerID: "selected"}}, got)
	require.NoError(t, Decode([]byte(`{"target":null,"count":0}`), &got))
	require.Equal(t, request{}, got, "explicit null must clear the previous target")

	for _, tc := range []struct{ name, input string }{
		{"empty", ""},
		{"invalid UTF-8", "{\"target\":{\"WorkerID\":\"\xff\",\"enabled\":false},\"count\":0}"},
		{"wrong case", `{"target":{"workerid":"w","enabled":false},"count":1}`},
		{"absent nested field", `{"target":{"WorkerID":"w"},"count":1}`},
		{"unknown nested field", `{"target":{"WorkerID":"w","enabled":true,"extra":0},"count":1}`},
		{"escaped duplicate", `{"target":{"WorkerID":"w","enabled":false,"\u0065nabled":true},"count":1}`},
		{"required pointer missing", `{"count":1}`},
		{"null scalar", `{"target":null,"count":null}`},
		{"negative", `{"target":null,"count":-1}`},
		{"overflow", `{"target":null,"count":4294967296}`},
		{"second message", `{"target":null,"count":1}{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Error(t, Decode([]byte(tc.input), new(request)))
		})
	}
}
