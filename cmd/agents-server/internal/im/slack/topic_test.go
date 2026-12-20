package slack

import "testing"

func TestTopic(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"<@UA> T7-IMGZ 本人上传的测试图，仅回答颜色。", "T7-IMGZ 本人上传的测试图"},
		{"@Analyst 请只回复 17 加 9 的结果，不要再转交", "请只回复 17 加 9 的结果"},
		{"@AnalystQA 帮忙", "@AnalystQA 帮忙"},
		{"@Analyst: Check v1.2.3 now. Reply tomorrow", "Check v1.2.3 now"},
		{"<@UA>   DQA-C 私聊审批验收。请只调用一次工具", "DQA-C 私聊审批验收"},
		{"本周 气温？\n下周天气", "本周 气温"},
		{"Review\nnew context", "Review"},
		{"example.org/page?id=23  1,024 entries", "example.org/page?id=23 1,024 entries"},
		{"<@UA> <@UB> test &amp; confirm", "test & confirm"},
		{"<@UB> <@UA> 验收 O。请两位独立回答", "验收 O"},
		{"<@UB> 读书会席位够吗？再请 <@UA> 核对", "读书会席位够吗"},
		{"<@UB|Researcher>：座位够吗？\n<@UA|Analyst> 请核对", "座位够吗"},
		{"<@UB>、<@UA>，夜间模式", "夜间模式"},
		{"<@UB> <@UA>", ""},
		{":crescent_moon: 睡前阅读提醒。请列三条", "🌙 睡前阅读提醒"},
		{":rocket:起飞，准备好了吗？", "🚀起飞，准备好了吗"},
		{"<@UA> :+1::skin-tone-3: :tada::sparkles: :zzz_custom:", "👍🏼 🎉✨ :zzz_custom:"},
		{":thumbsup::skin-tone-2: :thumbsdown: :-1: :wave::skin-tone-6:", "👍🏻 👎 👎 👋🏿"},
		{":white_check_mark: Review :warning: :bug: :eyes:", "✅ Review ⚠️ 🐛 👀"},
		{"🌙 :abacus: :zzz_custom: :bell:", "🌙 :abacus: :zzz_custom: 🔔"},
		{"`:rocket:` 和 <https://example.org/:heart:> :heart:", "`:rocket:` 和 <https://example.org/:heart:> ❤️"},
		{"src/main.go:100:4 main.ts:100: :100:", "src/main.go:100:4 main.ts:100: 💯"},
		{"2001:db8::100:1 [::100:abcd] fe80:1:2:100::3", "2001:db8::100:1 [::100:abcd] fe80:1:2:100::3"},
		{"https://example.org/:100: [docs](/:100:) :100:", "https://example.org/:100: [docs](/:100:) 💯"},
		{"得分:100:分 :100::+1::skin-tone-3::100:", "得分💯分 💯👍🏼💯"},
		{"~~~ :100: ~~~ :100:", "~~~ :100: ~~~ 💯"},
		{"12:30 会议 :unknown: 🎈", "12:30 会议 :unknown: 🎈"},
		{"<@UB> 的配置", "@UB 的配置"},
		{"<@UA|Analyst> Ask <@UB> about this", "Ask @UB about this"},
		{"&lt;@UA&gt; literal", "<@UA> literal"},
		{"[Unread attachment · me.txt]", "[Unread attachment · me.txt]"},
		{"<@UA> ", ""},
	} {
		if got := Topic(tc.text, "UA", "Analyst"); got != tc.want {
			t.Errorf("topic(%q)=%q, want %q", tc.text, got, tc.want)
		}
	}
	for _, tc := range []struct {
		files  []string
		images bool
		want   string
	}{
		{nil, false, "Slack message"},
		{[]string{"a"}, true, "Image"},
		{[]string{"a", "b", "c", "d"}, true, "4 images"},
		{[]string{"file.1.pdf"}, false, "file.1.pdf"},
		{[]string{"a", "b"}, false, "2 attachments"},
	} {
		if got := FileTopic(tc.files, tc.images); got != tc.want {
			t.Errorf("files: got %q, want %q", got, tc.want)
		}
	}
}

func TestEmojiDictionary(t *testing.T) {
	codes := Emoji()
	for code, symbol := range codes {
		if symbol == "" || Topic(code, "", "") != symbol {
			t.Errorf("topic and message disagree for %q: %q", code, symbol)
		}
	}
	// The API's copy must not affect title generation or another request.
	delete(codes, ":crescent_moon:")
	if Topic(":crescent_moon:", "", "") != "🌙" || Emoji()[":crescent_moon:"] != "🌙" {
		t.Fatal("mutating a snapshot changed the shared dictionary")
	}
}
