package slack

import "maps"

// Keep the colons so topics and the workbench can look up the exact same
// tokens. Unlisted shortcodes, including workspace emoji, stay literal.
var commonEmoji = map[string]string{
	// Reactions and gestures.
	":+1:": "👍", ":thumbsup:": "👍", ":-1:": "👎", ":thumbsdown:": "👎",
	":wave:": "👋", ":clap:": "👏", ":pray:": "🙏", ":raised_hands:": "🙌",
	":ok_hand:": "👌", ":muscle:": "💪", ":handshake:": "🤝", ":eyes:": "👀",
	":skin-tone-2:": "🏻", ":skin-tone-3:": "🏼", ":skin-tone-4:": "🏽",
	":skin-tone-5:": "🏾", ":skin-tone-6:": "🏿",

	// Faces and celebrations.
	":smile:": "😄", ":slightly_smiling_face:": "🙂", ":grinning:": "😀", ":joy:": "😂",
	":blush:": "😊", ":wink:": "😉", ":sweat_smile:": "😅", ":sunglasses:": "😎",
	":thinking_face:": "🤔", ":thinking:": "🤔", ":heart_eyes:": "😍", ":sob:": "😭",
	":heart:": "❤️", ":blue_heart:": "💙", ":green_heart:": "💚", ":broken_heart:": "💔",
	":tada:": "🎉", ":confetti_ball:": "🎊", ":sparkles:": "✨", ":star:": "⭐",
	":fire:": "🔥", ":rocket:": "🚀", ":100:": "💯", ":trophy:": "🏆",

	// Status, work and reminders.
	":white_check_mark:": "✅", ":heavy_check_mark:": "✔️", ":x:": "❌", ":warning:": "⚠️",
	":question:": "❓", ":exclamation:": "❗", ":red_circle:": "🔴", ":large_green_circle:": "🟢",
	":bulb:": "💡", ":bug:": "🐛", ":wrench:": "🔧", ":computer:": "💻",
	":memo:": "📝", ":books:": "📚", ":book:": "📖", ":open_book:": "📖",
	":link:": "🔗", ":pushpin:": "📌", ":speech_balloon:": "💬", ":mega:": "📣",
	":calendar:": "📆", ":date:": "📅", ":bell:": "🔔", ":alarm_clock:": "⏰",
	":hourglass_flowing_sand:": "⏳", ":hourglass:": "⌛", ":coffee:": "☕", ":zzz:": "💤",
	":sunny:": "☀️", ":crescent_moon:": "🌙",
}

// Emoji returns a snapshot of the topic dictionary for IM message display.
func Emoji() map[string]string { return maps.Clone(commonEmoji) }
