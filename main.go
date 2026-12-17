package main

import (
	"context"
	"log"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"

	"notype/internal/agent"
	appservice "notype/internal/app"
	"notype/internal/config"
	"notype/internal/mcp"
	"notype/internal/memory"
	"notype/internal/native"
	"notype/internal/overlay"
	"notype/internal/telemetry"
)

// mygoSecretStore adapts mygo.Secrets (macOS Keychain) to config.SecretStore.
type mygoSecretStore struct {
	mod mygo.SecretsModule
}

func (s mygoSecretStore) Get(key string) (string, error) {
	b, err := s.mod.Get(key)
	return string(b), err
}

func (s mygoSecretStore) Set(key, value string) error {
	return s.mod.Set(key, []byte(value))
}

func (s mygoSecretStore) Delete(key string) error {
	return s.mod.Delete(key)
}

func main() {
	cfgRoot, err := os.UserConfigDir()
	if err != nil || cfgRoot == "" {
		cfgRoot = "."
	}
	dataDir := filepath.Join(cfgRoot, "NoType")

	// Headless MCP stdio server mode: `notype mcp`
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		cfgMgr, err := config.NewManager(dataDir, nil)
		if err != nil {
			log.Fatalf("init config: %v", err)
		}
		ledger, err := telemetry.NewLedger(dataDir)
		if err != nil {
			log.Fatalf("init telemetry: %v", err)
		}
		driver := native.NewDefaultDriver()
		defer driver.Close()
		engine := agent.NewEngine(cfgMgr, driver, ledger, agent.Callbacks{})
		if vfs, err := memory.NewVFS(dataDir, nil); err == nil {
			engine.SetVFS(vfs)
		}
		srv := mcp.NewServer(engine, driver)
		if err := srv.ServeStdio(context.Background(), os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}

	app := mygo.App
	app.SetName("NoType")

	secrets := mygoSecretStore{mod: mygo.Secrets.Service("dev.notype.skydive")}
	cfgMgr, err := config.NewManager(dataDir, secrets)
	if err != nil {
		log.Fatalf("init config: %v", err)
	}

	ledger, err := telemetry.NewLedger(dataDir)
	if err != nil {
		log.Fatalf("init telemetry ledger: %v", err)
	}

	driver := native.NewDefaultDriver()
	defer driver.Close()

	var (
		controlWin *mygo.Window
		overlayWin *mygo.Window
	)

	engine := agent.NewEngine(cfgMgr, driver, ledger, agent.Callbacks{
		OnOverlay: func(st overlay.State) {
			if overlayWin != nil {
				appservice.OverlayEvent.Emit(overlayWin, st)
				if st.Active {
					overlayWin.Show()
				} else {
					overlayWin.Hide()
				}
			}
		},
		OnStep: func(ev agent.StepEvent) {
			if controlWin != nil {
				appservice.StepEvent.Emit(controlWin, ev)
			}
		},
		OnConfirm: func(req agent.ConfirmationRequest) {
			if controlWin != nil {
				appservice.ConfirmEvent.Emit(controlWin, req)
				controlWin.Show()
				controlWin.Focus()
			}
		},
		OnRunDone: func(rec telemetry.RunRecord) {
			if controlWin != nil {
				appservice.RunDoneEvent.Emit(controlWin, rec)
			}
		},
	})
	if vfs, err := memory.NewVFS(dataDir, secrets); err == nil {
		engine.SetVFS(vfs)
	} else {
		log.Printf("init memory vfs: %v", err)
	}

	svc := appservice.NewService(cfgMgr, driver, engine, ledger)
	mygo.Bind(svc)

	app.WhenReady(func() {
		// 1. Full-screen transparent click-through Skydive Overlay window.
		disp := mygo.Screen.PrimaryDisplay()
		overlayWin = mygo.NewWindow(mygo.WindowOptions{
			Title:         "NoType Overlay",
			URL:           "/#/overlay",
			X:             disp.Bounds.X,
			Y:             disp.Bounds.Y,
			Width:         disp.Bounds.Width,
			Height:        disp.Bounds.Height,
			Frameless:     true,
			Transparent:   true,
			DisableShadow: true,
			AlwaysOnTop:   true,
			Panel:         true,
			Hidden:        true,
		})
		overlayWin.SetIgnoreMouseEvents(true)

		// 2. Floating Skydive Control Panel (Panel: true stays above apps without stealing focus).
		controlWin = mygo.NewWindow(mygo.WindowOptions{
			Title:           "NoType",
			URL:             "/",
			Width:           440,
			Height:          600,
			MinWidth:        380,
			MinHeight:       460,
			TitleBarStyle:   mygo.TitleBarHidden,
			TitleBarHeight:  44,
			CornerRadius:    16,
			AlwaysOnTop:     true,
			Panel:           true,
			BackgroundColor: "#0e1015",
			StateKey:        "notype-control-panel",
		})

		// 3. Menu-bar tray icon & quick menu.
		tray, err := mygo.NewTray(mygo.TrayOptions{
			Title:   "NoType",
			ToolTip: "NoType — Open-Source Skydive Agent",
		})
		if err == nil {
			tray.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
				{Label: "打开控制面板", Click: func(*mygo.MenuItem, *mygo.Window) {
					controlWin.Show()
					controlWin.Focus()
				}},
				{Label: "急停当前任务", Click: func(*mygo.MenuItem, *mygo.Window) {
					engine.Stop()
				}},
				mygo.Separator(),
				{Role: mygo.RoleQuit},
			}))
		}

		// 4. Global shortcuts: toggle panel (OS-aware) & emergency stop.
		talkShortcut := cfgMgr.Get().TalkShortcut
		if talkShortcut == "" {
			talkShortcut = "Ctrl+Space"
		}
		_ = mygo.GlobalShortcut.Register(talkShortcut, func() {
			if controlWin.IsVisible() {
				controlWin.Hide()
			} else {
				controlWin.Show()
				controlWin.Focus()
			}
		})
		_ = mygo.GlobalShortcut.Register("CmdOrCtrl+Shift+Escape", func() {
			engine.Stop()
		})
	})

	// Keep alive in menu bar when window is closed.
	app.OnWindowAllClosed(func() {})
	app.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows && controlWin != nil {
			controlWin.Show()
		}
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
