package verdict

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	const good = `{"verdict":"pass","summary":"ok","findings":[{"message":"fix","severity":"minor","file":"x","line":2}]}`
	for input, want := range map[string]string{good: "pass", "```json\n" + good + "\n```": "pass", "```\n" + good + "\n```": "pass", strings.Replace(good, "pass", "fail", 1): "fail", strings.Replace(good, "minor", "blocker", 1): "fail", `{"verdict":"pass","summary":"ok","findings":[]}`: "pass"} {
		if v, err := Parse(input); err != nil || v.Verdict != want {
			t.Errorf("%s: %+v %v", input, v, err)
		}
	}
	for _, c := range [][2]string{{"verdict", "Verdict"}, {"message", "Message"}, {"pass", "yes"}, {"minor", "bad"}, {"ok", " "}, {"fix", ""}, {"2", "null"}, {"2", "2.1"}, {"2", `2,"line":3`}, {"2", `2,"unknown":3`}, {"2", `2,"Line":3`}, {`"summary"`, `"verdict":"fail","summary"`}, {`"summary"`, `"extra":1,"summary"`}} {
		if _, err := Parse(strings.Replace(good, c[0], c[1], 1)); err == nil {
			t.Error(c)
		}
	}
	for _, s := range []string{"", good + "{}", good + " garbage", "[]", "null", "```yaml\n" + good + "\n```", `{"verdict":"pass","summary":"ok","findings":null}`, `{"verdict":"pass","summary":"ok"}`} {
		if _, err := Parse(s); err == nil {
			t.Error(s)
		}
	}
}
