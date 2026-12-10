package proxy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestChatToResponses(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     map[string]string // field → JSON
		dropped  string
		adjusted string
	}{
		{name: "tool_choice auto", in: `{"model":"m","tool_choice":"auto","messages":[]}`, want: map[string]string{"tool_choice": `"auto"`}},
		{name: "tool_choice required", in: `{"model":"m","tool_choice":"required","messages":[]}`, want: map[string]string{"tool_choice": `"required"`}},
		{name: "tool_choice none", in: `{"model":"m","tool_choice":"none","messages":[]}`, want: map[string]string{"tool_choice": `"none"`}},
		{name: "tool_choice function", in: `{"model":"m","tool_choice":{"type":"function","function":{"name":"f"}},"messages":[]}`,
			want: map[string]string{"tool_choice": `{"name":"f","type":"function"}`}},
		{name: "image parts", in: `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"image_url","image_url":{"url":"u"}}]}]}`,
			want: map[string]string{"input": `[{"content":[{"text":"a","type":"input_text"},{"image_url":"u","type":"input_image"}],"role":"user"}]`}},
		{name: "leading system to instructions, later system stays", in: `{"model":"m","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"},{"role":"system","content":"late"}]}`,
			want: map[string]string{"instructions": `"s"`, "input": `[{"content":"u","role":"user"},{"content":"late","role":"system"}]`}},
		{name: "dropped params", in: `{"model":"m","temperature":0,"top_p":1,"stop":"x","seed":1,"response_format":{"type":"text"},"messages":[]}`,
			dropped: "temperature,top_p,stop,seed,response_format"},
		{name: "max tokens raised", in: `{"model":"m","max_tokens":3,"messages":[]}`, want: map[string]string{"max_output_tokens": `16`},
			adjusted: `{"max_output_tokens":{"from":3,"to":16}}`},
		{name: "smaller of both caps", in: `{"model":"m","max_tokens":300,"max_completion_tokens":200,"messages":[]}`, want: map[string]string{"max_output_tokens": `200`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, _, tr, err := chatToResponses([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]json.RawMessage
			_ = json.Unmarshal(body, &got)
			for k, v := range tc.want {
				if string(got[k]) != v {
					t.Errorf("%s = %s, want %s", k, got[k], v)
				}
			}
			for _, k := range []string{"temperature", "top_p", "stop", "seed", "response_format", "messages"} {
				if _, ok := got[k]; ok {
					t.Errorf("%s forwarded", k)
				}
			}
			if strings.Join(tr.Dropped, ",") != tc.dropped {
				t.Errorf("dropped = %v, want %s", tr.Dropped, tc.dropped)
			}
			adj, _ := json.Marshal(tr.Adjusted)
			if tc.adjusted == "" && len(tr.Adjusted) > 0 || tc.adjusted != "" && string(adj) != tc.adjusted {
				t.Errorf("adjusted = %s, want %s", adj, tc.adjusted)
			}
		})
	}
	for _, rf := range []string{`{"type":"json_object"}`, `{"type":"json_schema","json_schema":{}}`} {
		_, _, _, err := chatToResponses([]byte(`{"model":"m","response_format":` + rf + `,"messages":[]}`))
		var re *RequestError
		if !errors.As(err, &re) || re.Param != "response_format" {
			t.Errorf("response_format %s = %v", rf, err)
		}
	}
	if _, _, _, err := chatToResponses([]byte(`nope`)); err == nil {
		t.Error("a non-JSON body translated")
	}
}

func TestResponsesStreamEdgeCases(t *testing.T) {
	run := func(in string) string {
		var b strings.Builder
		tr := &responsesTranslator{model: "m", calls: map[int]int{}, args: map[int]bool{}}
		if err := tr.stream(strings.NewReader(in), &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for _, tc := range []struct {
		name, in string
		want     []string
		not      []string
	}{
		{"args only on done", `data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","call_id":"c","name":"f"}}` + "\n" +
			`data: {"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","arguments":"{}"}}` + "\n" +
			`data: {"type":"response.completed","response":{}}` + "\n",
			[]string{`"index":0`, `"arguments":"{}"`, `"finish_reason":"tool_calls"`, "[DONE]"}, nil},
		{"done after deltas not repeated", `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"c","name":"f"}}` + "\n" +
			`data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"a\""}` + "\n" +
			`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","arguments":"{\"a\":1}"}}` + "\n" +
			`data: {"type":"response.completed","response":{}}` + "\n",
			[]string{`"arguments":"{\"a\""`}, []string{`"arguments":"{\"a\":1}"`}},
		{"content filter", `data: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"content_filter"}}}` + "\n",
			[]string{`"finish_reason":"content_filter"`, `"incomplete_reason":"content_filter"`}, nil},
		{"unknown incomplete reason", `data: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"other"}}}` + "\n",
			[]string{`"finish_reason":"stop"`, `"incomplete_reason":"other"`}, nil},
		{"truncated", `data: {"type":"response.output_text.delta","delta":"x"}` + "\n",
			[]string{`"code":"stream_truncated"`, "[DONE]"}, nil},
		{"error event", `data: {"type":"error","code":"rate_limit","message":"slow down"}` + "\n",
			[]string{`"code":"rate_limit"`, `"message":"slow down"`, "[DONE]"}, nil},
	} {
		out := run(tc.in)
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: missing %s in\n%s", tc.name, w, out)
			}
		}
		for _, w := range tc.not {
			if strings.Contains(out, w) {
				t.Errorf("%s: unexpected %s in\n%s", tc.name, w, out)
			}
		}
	}
}
