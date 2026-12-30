package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/masking"
	"github.com/x500x/local-mcp-go/internal/skydive"
	"github.com/x500x/local-mcp-go/internal/skydive/turn"
)

func runSkydiveEngineCmd() {
	os.Exit(skydive.RunEngineStdio(os.Stdin, os.Stdout))
}

func runSkydiveCmd(args []string) {
	fs := flag.NewFlagSet("localmcp skydive", flag.ExitOnError)
	modelFlag := fs.String("model", "", "Vision model ID (auto-discovers from local Magpie gateway when omitted)")
	transcribeFlag := fs.String("transcribe-model", "", "Optional /v1/audio/transcriptions model ID for Direct-mode voice")
	gatewayFlag := fs.String("gateway", "", "OpenAI-compatible /v1 or Magpie gateway URL (default: http://127.0.0.1:3425)")
	apiKeyFlag := fs.String("api-key", "", "API key (optional for local Magpie gateway)")
	accountFlag := fs.String("account", "", "Optional X-Magpie-Account header")
	modeFlag := fs.String("mode", "", "Transport mode: auto|direct|webrtc")
	speedFlag := fs.String("speed", "", "Action speed: deliberate|balanced|fast")
	displayFlag := fs.Int("display", -1, "Target display ID (0 = primary)")
	instrFlag := fs.String("instructions", "", "Extra system instructions for Skydive")
	folderFlag := fs.String("folder", "", "Optional workspace folder hint")
	timeoutFlag := fs.Duration("timeout", 10*time.Minute, "Maximum session runtime")
	listModels := fs.Bool("models", false, "Probe gateway and list vision+tool models")
	showStatus := fs.Bool("status", false, "Print Skydive displays, grants, and gateway status as JSON")
	voiceFlag := fs.Bool("voice", false, "Enable two-way real-time voice conversation (host mic + TTS read-aloud with barge-in)")
	voiceLockFlag := fs.Bool("voice-lock", false, "Enable local Speaker Lock (only respond to enrolled voiceprint)")
	voiceThreshFlag := fs.Float64("voice-threshold", 0, "Voiceprint cosine similarity threshold (0.50-0.95, default 0.78)")
	noSysAudioGuardFlag := fs.Bool("no-system-audio-guard", false, "Disable external system playback bleed suppression")
	enrollVoiceFlag := fs.Bool("enroll-voice", false, "Record 4s from host microphone to enroll speaker voiceprint and exit")
	appendVoiceFlag := fs.Bool("append-voice", false, "Record 4s from host microphone and append sample to existing voiceprint")
	clearVoiceFlag := fs.Bool("clear-voiceprint", false, "Clear enrolled local speaker voiceprint and exit")
	hideWinFlag := fs.Bool("hide-windows", false, "Hide task windows during Skydive (default: false / visible on desktop)")
	showWinFlag := fs.Bool("show-windows", false, "Keep windows visible on desktop during Skydive (default)")
	forgetMem := fs.Bool("forget", false, "Clear 30-day Skydive task memory and exit")
	_ = fs.Parse(args)

	cwd, _ := os.Getwd()
	cfg := core.NewRuntimeConfig(cwd)
	maskMgr := masking.NewManagerWithEnv(cfg.State().ArtifactDir, cfg.EnvLookup)
	privacy := &skydive.PrivacyHook{
		Enabled: func() bool { return maskMgr != nil && maskMgr.Wanted() },
		MaskText: func(s string) string {
			return maskMgr.MaskText("skydive", s)
		},
		MaskJPEG: func(raw []byte) []byte {
			return maskMgr.MaskImageBytes("skydive", turn.StillType, raw)
		},
		RestoreJSON: func(raw json.RawMessage) json.RawMessage {
			return maskMgr.RestoreJSONBytes(raw)
		},
	}
	mgr := skydive.NewManager(cfg.State().ArtifactDir, func() skydive.Settings {
		s := cfg.State()
		vl := s.SkydiveVoiceLock || *voiceLockFlag
		vt := s.SkydiveVoiceThreshold
		if *voiceThreshFlag > 0 {
			vt = skydive.NormalizeVoiceThreshold(*voiceThreshFlag)
		}
		sg := s.SkydiveSystemAudioGuard
		if *noSysAudioGuardFlag {
			sg = false
		}
		return skydive.Settings{
			BaseURL:          s.SkydiveBaseURL,
			APIKey:           s.SkydiveAPIKey,
			Account:          s.SkydiveAccount,
			Model:            s.SkydiveModel,
			TranscribeModel:  s.SkydiveTranscribeModel,
			Mode:             s.SkydiveMode,
			Speed:            skydive.Speed(s.SkydiveSpeed),
			Display:          uint32(max(0, s.SkydiveDisplay)),
			Voice:            s.SkydiveVoice,
			VoiceLock:        vl,
			VoiceThreshold:   vt,
			SystemAudioGuard: sg,
			Remember:         s.SkydiveRemember,
			HideWindows:      s.SkydiveHideWindows,
			Instructions:     s.SkydiveInstructions,
		}
	}, privacy)
	defer mgr.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *clearVoiceFlag {
		if err := mgr.ClearVoiceprint(); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		cfg.UpdateState(func(cs *core.ConfigState) {
			cs.SkydiveVoiceLock = false
		})
		_ = cfg.PersistToEnv()
		fmt.Println("Skydive speaker voiceprint cleared.")
		return
	}

	if *enrollVoiceFlag || *appendVoiceFlag {
		fmt.Fprintln(os.Stderr, "[skydive] Recording 4 seconds from host microphone — please speak naturally now...")
		ectx, ecancel := context.WithTimeout(ctx, 8*time.Second)
		vp, err := mgr.EnrollVoiceFromHostMic(ectx, 4*time.Second, *appendVoiceFlag)
		ecancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, "Voiceprint enrollment failed:", err)
			os.Exit(1)
		}
		cfg.UpdateState(func(cs *core.ConfigState) {
			cs.SkydiveVoiceLock = true
			if *voiceThreshFlag > 0 {
				cs.SkydiveVoiceThreshold = skydive.NormalizeVoiceThreshold(*voiceThreshFlag)
			}
		})
		_ = cfg.PersistToEnv()
		b, _ := json.MarshalIndent(vp, "", "  ")
		fmt.Println(string(b))
		return
	}

	if *forgetMem {
		if err := mgr.Forget(); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		fmt.Println("Skydive task memory cleared.")
		return
	}

	st := cfg.State()
	baseURL := cmp.Or(strings.TrimSpace(*gatewayFlag), st.SkydiveBaseURL, skydive.DefaultMagpieGateway)
	apiKey := cmp.Or(strings.TrimSpace(*apiKeyFlag), st.SkydiveAPIKey)

	if *listModels {
		ok, models, err := skydive.ProbeLocalMagpie(ctx, baseURL, apiKey)
		out, _ := json.MarshalIndent(map[string]any{
			"gateway":   baseURL,
			"reachable": ok,
			"models":    models,
			"error":     errString(err),
		}, "", "  ")
		fmt.Println(string(out))
		if !ok {
			os.Exit(1)
		}
		return
	}

	if *showStatus {
		b, _ := json.MarshalIndent(mgr.Status(ctx), "", "  ")
		fmt.Println(string(b))
		return
	}

	wantVoice := *voiceFlag || st.SkydiveVoice
	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" && !wantVoice {
		fmt.Fprintln(os.Stderr, "Usage: localmcp skydive [flags] \"<desktop task prompt>\"\n       localmcp skydive --voice [optional initial prompt]\n       localmcp skydive --status | --models | --forget")
		os.Exit(2)
	}

	var voicePtr *bool
	if *voiceFlag {
		v := true
		voicePtr = &v
	}

	var hideWinPtr *bool
	if *hideWinFlag {
		v := true
		hideWinPtr = &v
	} else if *showWinFlag {
		v := false
		hideWinPtr = &v
	}
	var dispPtr *uint32
	if *displayFlag >= 0 {
		d := uint32(*displayFlag)
		dispPtr = &d
	}

	runCtx, cancel := context.WithTimeout(ctx, *timeoutFlag)
	defer cancel()

	snap, err := mgr.Start(runCtx, skydive.StartRequest{
		Prompt:          prompt,
		Model:           *modelFlag,
		TranscribeModel: *transcribeFlag,
		BaseURL:         *gatewayFlag,
		APIKey:          *apiKeyFlag,
		Account:         *accountFlag,
		Mode:            *modeFlag,
		Speed:           skydive.Speed(strings.ToLower(strings.TrimSpace(*speedFlag))),
		Display:         dispPtr,
		Voice:           voicePtr,
		Instructions:    *instrFlag,
		Folder:          *folderFlag,
		HideWindows:     hideWinPtr,
		NewSession:      true,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "Skydive start failed:", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "[skydive] session=%s model=%s mode=%s voice=%v gateway=%s\n", snap.SessionID, snap.ActiveModel, snap.ActiveMode, snap.Voice, snap.ActiveGateway)
	if snap.Voice {
		fmt.Fprintln(os.Stderr, "[skydive] Live microphone active — speak anytime (press Ctrl+C to end session).")
	}

	printedSteps := 0
	lastHeard := ""
	afterSeq := snap.Seq
	for {
		snap = mgr.Wait(runCtx, afterSeq, false)
		afterSeq = snap.Seq
		if snap.LastHeard != "" && snap.LastHeard != lastHeard {
			lastHeard = snap.LastHeard
			fmt.Fprintf(os.Stderr, "[heard] %s\n", lastHeard)
		}
		for printedSteps < len(snap.Steps) {
			st := snap.Steps[printedSteps]
			printedSteps++
			fmt.Fprintf(os.Stderr, "[step %d] look=%dms think=%dms act=%dms actions=%v\n", st.Step, st.LookMs, st.ThinkMs, st.ActMs, st.Did)
			if strings.TrimSpace(st.Say) != "" {
				fmt.Println(st.Say)
			}
			if st.Error != "" {
				fmt.Fprintf(os.Stderr, "[step %d error] %s\n", st.Step, st.Error)
			}
		}
		if snap.Error != "" {
			fmt.Fprintln(os.Stderr, "Skydive error:", snap.Error)
			os.Exit(1)
		}
		if snap.State == skydive.Ended || snap.State == skydive.Paused {
			fmt.Fprintf(os.Stderr, "[skydive] %s (%s)\n", snap.State, snap.Reason)
			return
		}
		if snap.State == skydive.Ready && printedSteps > 0 && !snap.Voice {
			return
		}
		if runCtx.Err() != nil {
			fmt.Fprintln(os.Stderr, "Skydive stopped:", runCtx.Err())
			os.Exit(1)
		}
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
