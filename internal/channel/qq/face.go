package qq

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

// QQ delivers built-in emoji ("faces") inline in message content as tags like
//
//	<faceType=1,faceId="178",ext="eyJ0ZXh0Ijoi5pac55y856yRIn0=">
//
// where ext is base64 JSON such as {"text":"斜眼笑"}. Left as-is, the raw tag
// is shown in the conversation and the model has to guess its meaning.
var (
	faceTagRe = regexp.MustCompile(`<faceType=[^<>]*>`)
	faceIDRe  = regexp.MustCompile(`faceId="?([0-9]+)"?`)
	faceExtRe = regexp.MustCompile(`ext="([^"]*)"`)
)

// normalizeFaces replaces QQ face tags with a readable "[name]" placeholder.
func normalizeFaces(content string) string {
	if !strings.Contains(content, "<faceType=") {
		return content
	}
	return faceTagRe.ReplaceAllStringFunc(content, func(tag string) string {
		if m := faceExtRe.FindStringSubmatch(tag); m != nil {
			if name := decodeFaceExt(m[1]); name != "" {
				if emoji, ok := faceEmoji[name]; ok {
					return emoji
				}
				return "[" + name + "]"
			}
		}
		if m := faceIDRe.FindStringSubmatch(tag); m != nil {
			return "[表情#" + m[1] + "]"
		}
		return "[表情]"
	})
}

func decodeFaceExt(ext string) string {
	raw, err := base64.StdEncoding.DecodeString(ext)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(ext, "="))
		if err != nil {
			return ""
		}
	}
	var payload struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(payload.Text), "[]/")
}

// faceEmoji maps QQ face names to the closest Unicode emoji. QQ faces are
// proprietary images, so this is an approximation; unmapped names fall back
// to "[name]" to keep the meaning.
var faceEmoji = map[string]string{
	"惊讶": "😲", "撇嘴": "😟", "色": "😍", "发呆": "😳", "得意": "😎",
	"流泪": "😢", "害羞": "😊", "闭嘴": "🤐", "睡": "😴", "大哭": "😭",
	"尴尬": "😅", "发怒": "😡", "调皮": "😜", "呲牙": "😁", "微笑": "🙂",
	"难过": "🙁", "酷": "😎", "抓狂": "😫", "吐": "🤮", "偷笑": "🤭",
	"可爱": "🥰", "白眼": "🙄", "傲慢": "😤", "饥饿": "🤤", "困": "😪",
	"惊恐": "😱", "流汗": "😓", "憨笑": "😄", "悠闲": "😌", "奋斗": "💪",
	"咒骂": "🤬", "疑问": "❓", "嘘": "🤫", "晕": "😵", "折磨": "😖",
	"衰": "😩", "骷髅": "💀", "敲打": "🔨", "再见": "👋", "发抖": "🥶",
	"爱情": "💑", "猪头": "🐷", "拥抱": "🤗", "蛋糕": "🎂", "炸弹": "💣",
	"刀": "🔪", "菜刀": "🔪", "便便": "💩", "咖啡": "☕", "玫瑰": "🌹",
	"凋谢": "🥀", "爱心": "❤️", "心碎": "💔", "太阳": "☀️", "月亮": "🌙",
	"赞": "👍", "踩": "👎", "握手": "🤝", "胜利": "✌️", "飞吻": "😘",
	"怄火": "😠", "西瓜": "🍉", "冷汗": "😰", "擦汗": "😓", "抠鼻": "🤏",
	"鼓掌": "👏", "糗大了": "😖", "坏笑": "😏", "哈欠": "🥱", "鄙视": "😒",
	"委屈": "🥺", "快哭了": "😢", "阴险": "😈", "亲亲": "😚", "吓": "😨",
	"可怜": "🥺", "篮球": "🏀", "示爱": "😘", "抱拳": "🙏", "拳头": "✊",
	"差劲": "👎", "NO": "🙅", "OK": "👌", "喝彩": "🎉", "棒棒糖": "🍭",
	"茶": "🍵", "泪奔": "😭", "无奈": "😑", "卖萌": "😋", "斜眼笑": "😏",
	"doge": "🐶", "惊喜": "🤩", "笑哭": "😂", "托腮": "🤔", "捂脸": "🤦",
	"问号脸": "❓", "暗中观察": "👀", "emm": "😐", "吃瓜": "🍉", "呵呵哒": "🙂",
	"汪汪": "🐶", "狗头": "🐶", "合十": "🙏", "加油": "💪", "庆祝": "🎉",
	"礼物": "🎁", "红包": "🧧", "点赞": "👍", "比心": "🫶", "生气": "😠",
	"哭笑": "😂", "大笑": "😆", "开心": "😄", "哭": "😭", "火": "🔥",
	"啤酒": "🍺", "饭": "🍚", "药": "💊", "鬼魂": "👻", "眨眼睛": "😉",
}
