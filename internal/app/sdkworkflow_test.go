package app

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckPoll: the answer of a trigger is taken as a whole or refused as
// a whole (too many matches, a bad id, data that is no small JSON object,
// a long cursor), so no case starts from a broken answer.
func TestCheckPoll(t *testing.T) {
	match := func(id, data string) *pluginv1.PollResponse_Match {
		return &pluginv1.PollResponse_Match{Id: id, DataJson: data}
	}
	res, err := checkPoll(&pluginv1.PollResponse{Cursor: "7", Matches: []*pluginv1.PollResponse_Match{match("a-1", `{"n": 1}`), match("a-2", "")}})
	if err != nil || res.Cursor != "7" || len(res.Matches) != 2 || res.Matches[0].Data["n"] != float64(1) || res.Matches[1].Data == nil {
		t.Fatalf("a good answer: %+v %v", res, err)
	}
	many := make([]*pluginv1.PollResponse_Match, workflowPollMatches+1)
	for i := range many {
		many[i] = match("m", "")
	}
	for name, c := range map[string]struct {
		res  *pluginv1.PollResponse
		want string
	}{
		"too many":     {&pluginv1.PollResponse{Matches: many}, "more than"},
		"empty id":     {&pluginv1.PollResponse{Matches: []*pluginv1.PollResponse_Match{match("", "")}}, "valid id"},
		"long id":      {&pluginv1.PollResponse{Matches: []*pluginv1.PollResponse_Match{match(strings.Repeat("x", workflowMatchID+1), "")}}, "valid id"},
		"control":      {&pluginv1.PollResponse{Matches: []*pluginv1.PollResponse_Match{match("a\nb", "")}}, "valid id"},
		"not object":   {&pluginv1.PollResponse{Matches: []*pluginv1.PollResponse_Match{match("a", `[1]`)}}, "JSON object"},
		"null":         {&pluginv1.PollResponse{Matches: []*pluginv1.PollResponse_Match{match("a", `null`)}}, "JSON object"},
		"big data":     {&pluginv1.PollResponse{Matches: []*pluginv1.PollResponse_Match{match("a", `{"x":"`+strings.Repeat("x", workflowExtOutput)+`"}`)}}, "JSON object"},
		"long cursor":  {&pluginv1.PollResponse{Cursor: strings.Repeat("c", workflowPollCursor+1)}, "cursor"},
		"broken utf-8": {&pluginv1.PollResponse{Cursor: "\xff"}, "cursor"},
	} {
		if _, err := checkPoll(c.res); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
