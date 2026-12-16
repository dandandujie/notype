package brain

import (
	"regexp"
	"strings"
	"sync"

	"notype/internal/platform"
)

// InstantGrammar handles Tier 0 local zero-LLM commands in ~1ms ($0 cost)
// using OS-aware keyboard shortcuts (cmd on macOS, ctrl/alt on Windows & Linux).
type InstantGrammar struct {
	mu      sync.Mutex
	os      platform.OS
	lastCmd *Command
}

func NewInstantGrammar() *InstantGrammar {
	return NewInstantGrammarFor(platform.Current())
}

func NewInstantGrammarFor(o platform.OS) *InstantGrammar {
	return &InstantGrammar{os: o}
}

var (
	reOpenApp  = regexp.MustCompile(`^(?:open|launch|switch to|打开|启动|切换到)\s+(.+)$`)
	reTypeText = regexp.MustCompile(`^(?:type|input|输入|打字)\s+(.+)$`)
	rePressKey = regexp.MustCompile(`^(?:press|hit|按|按下)\s+([a-zA-Z0-9+\-_]+)$`)
)

// Match attempts to resolve a user utterance locally without calling any LLM.
func (g *InstantGrammar) Match(input string) (Command, bool) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return Command{}, false
	}
	lower := strings.ToLower(raw)
	lower = strings.TrimRight(lower, ".!?。！？")

	g.mu.Lock()
	defer g.mu.Unlock()

	mod := platform.Modifier(g.os)

	// Repeat last instant command ("again", "a little more", "再来一次").
	switch lower {
	case "again", "a little more", "more", "再来一次", "继续", "再滚一点":
		if g.lastCmd != nil {
			cp := *g.lastCmd
			return cp, true
		}
		return Command{}, false
	}

	var cmd Command
	matched := true

	switch lower {
	case "scroll down", "向下滚", "往下滚", "下滚", "向下滑动":
		cmd = Command{Type: CmdScroll, DX: 0, DY: -420, Raw: raw}
	case "scroll up", "向上滚", "往上滚", "上滚", "向上滑动":
		cmd = Command{Type: CmdScroll, DX: 0, DY: 420, Raw: raw}
	case "scroll left", "向左滚", "往左滚":
		cmd = Command{Type: CmdScroll, DX: 320, DY: 0, Raw: raw}
	case "scroll right", "向右滚", "往右滚":
		cmd = Command{Type: CmdScroll, DX: -320, DY: 0, Raw: raw}
	case "next tab", "下一个标签", "下一个标签页", "切到下一个标签":
		cmd = Command{Type: CmdPress, KeyCombo: "ctrl+tab", Raw: raw}
	case "prev tab", "previous tab", "上一个标签", "上一个标签页":
		cmd = Command{Type: CmdPress, KeyCombo: "ctrl+shift+tab", Raw: raw}
	case "new tab", "新建标签", "新建标签页":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+t", Raw: raw}
	case "close tab", "关闭标签", "关闭标签页":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+w", Raw: raw}
	case "zoom in", "放大":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+=", Raw: raw}
	case "zoom out", "缩小":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+-", Raw: raw}
	case "reset zoom", "重置缩放":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+0", Raw: raw}
	case "undo", "撤销":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+z", Raw: raw}
	case "redo", "重做":
		cmd = Command{Type: CmdPress, KeyCombo: platform.RedoShortcut(g.os), Raw: raw}
	case "copy", "复制":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+c", Raw: raw}
	case "paste", "粘贴":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+v", Raw: raw}
	case "select all", "全选":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+a", Raw: raw}
	case "save", "保存":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+s", Raw: raw}
	case "refresh", "reload", "刷新":
		cmd = Command{Type: CmdPress, KeyCombo: mod + "+r", Raw: raw}
	case "go back", "back", "后退", "返回上一页":
		cmd = Command{Type: CmdPress, KeyCombo: platform.BackShortcut(g.os), Raw: raw}
	case "go forward", "forward", "前进":
		cmd = Command{Type: CmdPress, KeyCombo: platform.ForwardShortcut(g.os), Raw: raw}
	case "enter", "return", "press enter", "回车", "确认":
		cmd = Command{Type: CmdPress, KeyCombo: "return", Raw: raw}
	case "escape", "esc", "取消":
		cmd = Command{Type: CmdPress, KeyCombo: "escape", Raw: raw}
	default:
		matched = false
	}

	if !matched {
		if m := reOpenApp.FindStringSubmatch(raw); len(m) == 2 {
			target := strings.TrimSpace(strings.TrimRight(m[1], ".!?。！？"))
			// Avoid hijacking complex multi-clause requests like "open Safari and search..."
			if target != "" && !strings.Contains(strings.ToLower(target), " and ") && !strings.Contains(target, "然后") && !strings.Contains(target, "并") {
				cmd = Command{Type: CmdOpenApp, AppName: target, Raw: raw}
				matched = true
			}
		} else if m := reTypeText.FindStringSubmatch(raw); len(m) == 2 {
			text := strings.TrimSpace(m[1])
			if text != "" {
				cmd = Command{Type: CmdType, Text: text, Raw: raw}
				matched = true
			}
		} else if m := rePressKey.FindStringSubmatch(raw); len(m) == 2 {
			cmd = Command{Type: CmdPress, KeyCombo: strings.ToLower(strings.TrimSpace(m[1])), Raw: raw}
			matched = true
		}
	}

	if matched {
		cp := cmd
		g.lastCmd = &cp
	}
	return cmd, matched
}
