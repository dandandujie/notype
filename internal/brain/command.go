package brain

import (
	"fmt"
	"strconv"
	"strings"
)

// CommandType identifies one atomic desktop or overlay action.
// Aligns with Freefall's streaming command DSL + AX background actions.
type CommandType string

const (
	CmdAXPress     CommandType = "ax_press"
	CmdAXSet       CommandType = "ax_set"
	CmdClick       CommandType = "click"
	CmdDoubleClick CommandType = "double_click"
	CmdRightClick  CommandType = "right_click"
	CmdType        CommandType = "type"
	CmdPress       CommandType = "press"
	CmdScroll      CommandType = "scroll"
	CmdOpenApp     CommandType = "open_app"
	CmdAnnotate    CommandType = "annotate" // alias: box X Y W H "label"
	CmdCircle      CommandType = "circle"   // circle X Y R "label"
	CmdArrow       CommandType = "arrow"    // arrow X1 Y1 X2 Y2 "label"
	CmdAnswer      CommandType = "answer"   // answer "full written card"
	CmdInspect     CommandType = "inspect"  // inspect X Y W H (zoom crop for follow-up turn)
	CmdNoteRead    CommandType = "note_read"   // note_read <memory.md|preferences.md|notes.md|apps/app.md>
	CmdNoteWrite   CommandType = "note_write"  // note_write <path> "<content>"
	CmdNoteAppend  CommandType = "note_append" // note_append <path> "<line>"
	CmdClear       CommandType = "clear"       // clear overlay
	CmdSay         CommandType = "say"
	CmdWait        CommandType = "wait"
	CmdDone        CommandType = "done"
)

// Command represents one executable line emitted by Tier 0, Tier 1 (JEV), or Tier 2 (Planner).
type Command struct {
	Type      CommandType `json:"type"`
	ElementID string      `json:"elementId,omitempty"`
	NotePath  string      `json:"notePath,omitempty"`
	X         float64     `json:"x,omitempty"`
	Y         float64     `json:"y,omitempty"`
	W         float64     `json:"w,omitempty"`
	H         float64     `json:"h,omitempty"`
	X2        float64     `json:"x2,omitempty"`
	Y2        float64     `json:"y2,omitempty"`
	Radius    float64     `json:"radius,omitempty"`
	DX        int         `json:"dx,omitempty"`
	DY        int         `json:"dy,omitempty"`
	Text      string      `json:"text,omitempty"`
	KeyCombo  string      `json:"keyCombo,omitempty"`
	AppName   string      `json:"appName,omitempty"`
	Millis    int         `json:"millis,omitempty"`
	Raw       string      `json:"raw,omitempty"`
}

// ParseCommandLine parses one line of the streaming DSL into a Command.
func ParseCommandLine(line string) (Command, bool, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "```") {
		return Command{}, false, nil
	}
	if strings.HasPrefix(trimmed, "- ") {
		trimmed = strings.TrimSpace(trimmed[2:])
	}

	tokens := splitDSLTokens(trimmed)
	if len(tokens) == 0 {
		return Command{}, false, nil
	}

	verb := strings.ToLower(tokens[0])
	cmd := Command{Raw: trimmed}

	switch verb {
	case "ax_press":
		if len(tokens) < 2 {
			return cmd, false, fmt.Errorf("ax_press requires element id")
		}
		cmd.Type = CmdAXPress
		cmd.ElementID = tokens[1]
		return cmd, true, nil

	case "ax_set":
		if len(tokens) < 3 {
			return cmd, false, fmt.Errorf("ax_set requires element id and text")
		}
		cmd.Type = CmdAXSet
		cmd.ElementID = tokens[1]
		cmd.Text = strings.Join(tokens[2:], " ")
		return cmd, true, nil

	case "click", "double_click", "double", "right_click":
		if len(tokens) < 3 {
			return cmd, false, fmt.Errorf("%s requires x y", verb)
		}
		x, err1 := strconv.ParseFloat(tokens[1], 64)
		y, err2 := strconv.ParseFloat(tokens[2], 64)
		if err1 != nil || err2 != nil {
			return cmd, false, fmt.Errorf("%s invalid coords: %q %q", verb, tokens[1], tokens[2])
		}
		switch verb {
		case "double", "double_click":
			cmd.Type = CmdDoubleClick
		case "right_click":
			cmd.Type = CmdRightClick
		default:
			cmd.Type = CmdClick
			// Support Freefall's `click X Y right` / `click X Y left x2` syntax.
			if len(tokens) >= 4 && strings.EqualFold(tokens[3], "right") {
				cmd.Type = CmdRightClick
			} else if len(tokens) >= 4 && strings.EqualFold(tokens[3], "x2") {
				cmd.Type = CmdDoubleClick
			}
		}
		cmd.X, cmd.Y = x, y
		return cmd, true, nil

	case "type":
		if len(tokens) < 2 {
			return cmd, false, fmt.Errorf("type requires text")
		}
		cmd.Type = CmdType
		cmd.Text = strings.Join(tokens[1:], " ")
		return cmd, true, nil

	case "press":
		if len(tokens) < 2 {
			return cmd, false, fmt.Errorf("press requires key combo")
		}
		cmd.Type = CmdPress
		cmd.KeyCombo = strings.ToLower(tokens[1])
		return cmd, true, nil

	case "scroll":
		if len(tokens) == 3 {
			dx, err1 := strconv.Atoi(tokens[1])
			dy, err2 := strconv.Atoi(tokens[2])
			if err1 != nil || err2 != nil {
				return cmd, false, fmt.Errorf("scroll invalid deltas")
			}
			cmd.Type = CmdScroll
			cmd.DX, cmd.DY = dx, dy
			return cmd, true, nil
		}
		// Support Freefall's `scroll X Y DX DY` form.
		if len(tokens) >= 5 {
			x, err1 := strconv.ParseFloat(tokens[1], 64)
			y, err2 := strconv.ParseFloat(tokens[2], 64)
			dx, err3 := strconv.Atoi(tokens[3])
			dy, err4 := strconv.Atoi(tokens[4])
			if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
				return cmd, false, fmt.Errorf("scroll invalid args")
			}
			cmd.Type = CmdScroll
			cmd.X, cmd.Y, cmd.DX, cmd.DY = x, y, dx, dy
			return cmd, true, nil
		}
		return cmd, false, fmt.Errorf("scroll requires dx dy or x y dx dy")

	case "open_app":
		if len(tokens) < 2 {
			return cmd, false, fmt.Errorf("open_app requires app name")
		}
		cmd.Type = CmdOpenApp
		cmd.AppName = strings.Join(tokens[1:], " ")
		return cmd, true, nil

	case "annotate", "box":
		if len(tokens) < 5 {
			return cmd, false, fmt.Errorf("%s requires x y w h [label]", verb)
		}
		x, err1 := strconv.ParseFloat(tokens[1], 64)
		y, err2 := strconv.ParseFloat(tokens[2], 64)
		w, err3 := strconv.ParseFloat(tokens[3], 64)
		h, err4 := strconv.ParseFloat(tokens[4], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return cmd, false, fmt.Errorf("%s invalid rect", verb)
		}
		cmd.Type = CmdAnnotate
		cmd.X, cmd.Y, cmd.W, cmd.H = x, y, w, h
		if len(tokens) > 5 {
			cmd.Text = strings.Join(tokens[5:], " ")
		}
		return cmd, true, nil

	case "circle":
		if len(tokens) < 4 {
			return cmd, false, fmt.Errorf("circle requires x y r [label]")
		}
		x, err1 := strconv.ParseFloat(tokens[1], 64)
		y, err2 := strconv.ParseFloat(tokens[2], 64)
		r, err3 := strconv.ParseFloat(tokens[3], 64)
		if err1 != nil || err2 != nil || err3 != nil {
			return cmd, false, fmt.Errorf("circle invalid args")
		}
		cmd.Type = CmdCircle
		cmd.X, cmd.Y, cmd.Radius = x, y, r
		if len(tokens) > 4 {
			cmd.Text = strings.Join(tokens[4:], " ")
		}
		return cmd, true, nil

	case "arrow":
		if len(tokens) < 5 {
			return cmd, false, fmt.Errorf("arrow requires x1 y1 x2 y2 [label]")
		}
		x1, err1 := strconv.ParseFloat(tokens[1], 64)
		y1, err2 := strconv.ParseFloat(tokens[2], 64)
		x2, err3 := strconv.ParseFloat(tokens[3], 64)
		y2, err4 := strconv.ParseFloat(tokens[4], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return cmd, false, fmt.Errorf("arrow invalid args")
		}
		cmd.Type = CmdArrow
		cmd.X, cmd.Y, cmd.X2, cmd.Y2 = x1, y1, x2, y2
		if len(tokens) > 5 {
			cmd.Text = strings.Join(tokens[5:], " ")
		}
		return cmd, true, nil

	case "answer":
		cmd.Type = CmdAnswer
		if len(tokens) > 1 {
			cmd.Text = strings.Join(tokens[1:], " ")
		}
		return cmd, true, nil

	case "inspect":
		if len(tokens) < 5 {
			return cmd, false, fmt.Errorf("inspect requires x y w h")
		}
		x, err1 := strconv.ParseFloat(tokens[1], 64)
		y, err2 := strconv.ParseFloat(tokens[2], 64)
		w, err3 := strconv.ParseFloat(tokens[3], 64)
		h, err4 := strconv.ParseFloat(tokens[4], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return cmd, false, fmt.Errorf("inspect invalid rect")
		}
		cmd.Type = CmdInspect
		cmd.X, cmd.Y, cmd.W, cmd.H = x, y, w, h
		return cmd, true, nil

	case "note_read":
		if len(tokens) < 2 {
			return cmd, false, fmt.Errorf("note_read requires virtual path")
		}
		cmd.Type = CmdNoteRead
		cmd.NotePath = tokens[1]
		return cmd, true, nil

	case "note_write":
		if len(tokens) < 3 {
			return cmd, false, fmt.Errorf("note_write requires virtual path and content")
		}
		cmd.Type = CmdNoteWrite
		cmd.NotePath = tokens[1]
		cmd.Text = strings.Join(tokens[2:], " ")
		return cmd, true, nil

	case "note_append":
		if len(tokens) < 3 {
			return cmd, false, fmt.Errorf("note_append requires virtual path and content")
		}
		cmd.Type = CmdNoteAppend
		cmd.NotePath = tokens[1]
		cmd.Text = strings.Join(tokens[2:], " ")
		return cmd, true, nil

	case "clear":
		cmd.Type = CmdClear
		return cmd, true, nil

	case "say":
		cmd.Type = CmdSay
		if len(tokens) > 1 {
			cmd.Text = strings.Join(tokens[1:], " ")
		}
		return cmd, true, nil

	case "wait":
		ms := 250
		if len(tokens) >= 2 {
			if parsed, err := strconv.Atoi(tokens[1]); err == nil && parsed > 0 {
				if parsed > 10000 {
					parsed = 10000
				}
				ms = parsed
			}
		}
		cmd.Type = CmdWait
		cmd.Millis = ms
		return cmd, true, nil

	case "done":
		cmd.Type = CmdDone
		if len(tokens) > 1 {
			cmd.Text = strings.Join(tokens[1:], " ")
		}
		return cmd, true, nil

	default:
		return cmd, false, nil
	}
}

func splitDSLTokens(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	quoteChar := byte(0)
	escaped := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if inQuote {
			if c == quoteChar {
				inQuote = false
				out = append(out, cur.String())
				cur.Reset()
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '"' || c == '\'' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			inQuote = true
			quoteChar = c
			continue
		}
		if c == ' ' || c == '\t' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
