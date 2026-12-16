package safety

import (
	"fmt"
	"strings"

	"notype/internal/brain"
	"notype/internal/config"
	"notype/internal/native"
	"notype/internal/platform"
)

// Decision is the code-enforced safety verdict for one action.
type Decision struct {
	Allowed         bool    `json:"allowed"`
	NeedsConfirm    bool    `json:"needsConfirm"`
	Blocked         bool    `json:"blocked"`
	Reason          string  `json:"reason,omitempty"`
	RiskProbability float64 `json:"riskProbability,omitempty"`
}

var highRiskKeywords = []string{
	"send", "submit", "delete", "remove", "erase", "trash", "pay", "purchase",
	"buy", "checkout", "transfer", "confirm order", "wire", "publish", "post",
	"发送", "提交", "删除", "移除", "清空", "支付", "付款", "购买", "下单", "转账", "发布",
}

// IsExcludedApp returns true if bundleID/process name is on the user's privacy blocklist.
func IsExcludedApp(bundleID string, excluded []string) bool {
	b := strings.ToLower(strings.TrimSpace(bundleID))
	if b == "" {
		return false
	}
	for _, ex := range excluded {
		if strings.ToLower(strings.TrimSpace(ex)) == b {
			return true
		}
	}
	return false
}

func isSecureRole(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	return r == "axsecuretextfield" || r == "password" || r == "role_password_text" || r == "winpasswordedit"
}

// Evaluate applies deterministic cross-platform code-level safety rules + JEV risk probability.
func Evaluate(
	cfg config.Config,
	app native.AppInfo,
	cmd brain.Command,
	targetEl *native.AXElement,
	jevRiskProb float64,
) Decision {
	switch cmd.Type {
	case brain.CmdAnnotate, brain.CmdSay, brain.CmdWait, brain.CmdDone:
		return Decision{Allowed: true}
	}

	osTarget := cfg.EffectivePlatform()

	if IsExcludedApp(app.BundleID, cfg.ExcludedBundleIDs) || IsExcludedApp(app.Name, cfg.ExcludedBundleIDs) {
		return Decision{
			Blocked: true,
			Reason:  fmt.Sprintf("已拦截：当前应用 %s (%s) 在隐私排除列表中", app.Name, app.BundleID),
		}
	}

	if targetEl != nil && (targetEl.Secure || isSecureRole(targetEl.Role)) {
		return Decision{
			Blocked: true,
			Reason:  "已拦截：禁止自动操作密码输入框",
		}
	}

	// Hard deny: destructive shell / PowerShell commands when typing text.
	if cmd.Type == brain.CmdType || cmd.Type == brain.CmdAXSet {
		if bad, reason := platform.IsDangerousShellText(osTarget, cmd.Text); bad {
			return Decision{
				Blocked: true,
				Reason:  reason,
			}
		}
	}

	if cfg.Mode == config.ModeGuide || cfg.Mode == config.ModeDryRun {
		return Decision{Allowed: true}
	}

	// Always-confirm OS-specific destructive shortcuts (quit, close, permanent delete),
	// matching freefall/safety/gate.py where CLOSE_COMBOS still ask even if ConfirmRisky is off.
	if cmd.Type == brain.CmdPress {
		if riskyCombo, desc := platform.IsDangerousCombo(osTarget, cmd.KeyCombo); riskyCombo {
			return Decision{
				NeedsConfirm:    true,
				RiskProbability: jevRiskProb,
				Reason:          fmt.Sprintf("检测到高危系统快捷键：%s，请确认后执行", desc),
			}
		}
	}

	if !cfg.ConfirmRisky {
		return Decision{Allowed: true, RiskProbability: jevRiskProb}
	}

	haystack := strings.ToLower(cmd.Raw + " " + cmd.Text)
	if targetEl != nil {
		haystack += " " + strings.ToLower(targetEl.Title+" "+targetEl.Label)
	}
	for _, kw := range highRiskKeywords {
		if strings.Contains(haystack, kw) {
			return Decision{
				NeedsConfirm:    true,
				RiskProbability: jevRiskProb,
				Reason:          fmt.Sprintf("检测到高风险操作关键词 %q，需要确认后执行", kw),
			}
		}
	}

	if jevRiskProb >= cfg.JEVRiskThreshold {
		return Decision{
			NeedsConfirm:    true,
			RiskProbability: jevRiskProb,
			Reason:          fmt.Sprintf("JEV 风险评分 %.0f%% 超过安全阈值，请确认执行", jevRiskProb*100),
		}
	}

	return Decision{Allowed: true, RiskProbability: jevRiskProb}
}
