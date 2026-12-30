package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/plugin"
	"github.com/x500x/local-mcp-go/internal/pluginrt"
	"github.com/x500x/local-mcp-go/internal/server"
)

func runPluginCmd(args []string) {
	sub := "list"
	var rest []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	} else {
		rest = args
	}

	if sub == "-h" || sub == "--help" || sub == "help" {
		printPluginUsage()
		return
	}

	cwd, _ := os.Getwd()
	cfg := core.NewRuntimeConfig(cwd)
	srv := server.New(cfg)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	switch sub {
	case "list", "ls":
		fs := flag.NewFlagSet("localmcp plugin list", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "Output full plugin status as JSON")
		_ = fs.Parse(rest)
		rtName, rtNote := srv.Plugins.RuntimeInfo()
		if *asJSON {
			b, _ := json.MarshalIndent(map[string]any{
				"preset":        srv.PluginRT.Preset(),
				"jsRuntime":     rtName,
				"jsRuntimeNote": rtNote,
				"builtins":      srv.PluginRT.Views(),
				"plugins":       srv.Plugins.ListViews(),
				"templates":     plugin.BuiltinTemplates(),
			}, "", "  ")
			fmt.Println(string(b))
			return
		}
		fmt.Printf("Built-in Modular Runtime (preset: %s)\n", srv.PluginRT.Preset())
		for _, bv := range srv.PluginRT.Views() {
			fmt.Printf("  %-14s state=%-8s enabled=%-5v essential=%-5v inUse=%d  %s\n",
				bv.ID, bv.State, bv.Enabled, bv.Essential, bv.InUseCount, bv.Name)
		}
		fmt.Printf("\nExternal Plugins (JS runtime: %s)\n", nonEmpty(rtName, "unavailable ("+rtNote+")"))
		installed := srv.Plugins.ListViews()
		if len(installed) == 0 {
			fmt.Println("  (none installed — try `localmcp plugin init starter-tools` or `localmcp plugin add <path|github:owner/repo|pkg>`)")
			return
		}
		for _, pv := range installed {
			status := "on"
			if !pv.Enabled {
				status = "off"
			}
			extra := ""
			if len(pv.MCPTools) > 0 {
				extra += " tools=[" + strings.Join(pv.MCPTools, ", ") + "]"
			}
			if pv.Page != nil {
				extra += " page=\"" + pv.Page.Title + "\""
			}
			if pv.Error != "" {
				extra += " error=" + pv.Error
			}
			fmt.Printf("  %-18s [%-3s] kind=%-10s spec=%s%s\n", pv.ShortName, status, pv.Kind, pv.Spec, extra)
		}

	case "builtin":
		fs := flag.NewFlagSet("localmcp plugin builtin", flag.ExitOnError)
		presetFlag := fs.String("preset", "", "Set built-in preset: all | essentials")
		enableFlag := fs.String("enable", "", "Enable a built-in plugin by ID")
		disableFlag := fs.String("disable", "", "Disable a built-in plugin by ID")
		_ = fs.Parse(rest)
		if *presetFlag != "" {
			if err := srv.PluginRT.SetPreset(*presetFlag); err != nil {
				fmt.Fprintln(os.Stderr, "Error:", err)
				os.Exit(1)
			}
			fmt.Printf("Built-in preset set to %q.\n", srv.PluginRT.Preset())
		}
		if *enableFlag != "" {
			if err := srv.PluginRT.SetEnabled(*enableFlag, true); err != nil {
				fmt.Fprintln(os.Stderr, "Error:", err)
				os.Exit(1)
			}
			fmt.Printf("Built-in plugin %q enabled.\n", *enableFlag)
		}
		if *disableFlag != "" {
			if err := srv.PluginRT.SetEnabled(*disableFlag, false); err != nil {
				fmt.Fprintln(os.Stderr, "Error:", err)
				os.Exit(1)
			}
			fmt.Printf("Built-in plugin %q disabled.\n", *disableFlag)
		}
		if *presetFlag == "" && *enableFlag == "" && *disableFlag == "" {
			b, _ := json.MarshalIndent(map[string]any{
				"preset":   srv.PluginRT.Preset(),
				"builtins": srv.PluginRT.Views(),
			}, "", "  ")
			fmt.Println(string(b))
		}

	case "init":
		if len(rest) == 0 {
			fmt.Fprintln(os.Stderr, "Available starter templates: starter-tools, starter-guard, starter-dashboard")
			os.Exit(2)
		}
		v, err := srv.Plugins.InitTemplate(ctx, rest[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))

	case "add", "install":
		if len(rest) == 0 {
			fmt.Fprintln(os.Stderr, "Usage: localmcp plugin add <local-path | github:owner/repo | npm-package>")
			os.Exit(2)
		}
		v, err := srv.Plugins.Install(ctx, rest[0], nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))

	case "enable", "on":
		if len(rest) == 0 {
			fmt.Fprintln(os.Stderr, "Usage: localmcp plugin enable <spec-or-short-name>")
			os.Exit(2)
		}
		if err := srv.Plugins.SetEnabled(ctx, rest[0], true); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		fmt.Printf("Plugin %q enabled.\n", rest[0])

	case "disable", "off":
		if len(rest) == 0 {
			fmt.Fprintln(os.Stderr, "Usage: localmcp plugin disable <spec-or-short-name>")
			os.Exit(2)
		}
		if err := srv.Plugins.SetEnabled(ctx, rest[0], false); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		fmt.Printf("Plugin %q disabled.\n", rest[0])

	case "options":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: localmcp plugin options <spec-or-short-name> '<json-object>'")
			os.Exit(2)
		}
		var opts map[string]any
		if err := json.Unmarshal([]byte(rest[1]), &opts); err != nil {
			fmt.Fprintln(os.Stderr, "Invalid JSON options:", err)
			os.Exit(1)
		}
		if err := srv.Plugins.SetOptions(ctx, rest[0], opts); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		fmt.Printf("Updated options for %q.\n", rest[0])

	case "remove", "rm":
		if len(rest) == 0 {
			fmt.Fprintln(os.Stderr, "Usage: localmcp plugin remove <spec-or-short-name>")
			os.Exit(2)
		}
		if err := srv.Plugins.Remove(ctx, rest[0]); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		fmt.Printf("Removed plugin %q (options remembered if reinstalled later).\n", rest[0])

	case "reload":
		if err := srv.Plugins.Reload(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "Reload error:", err)
			os.Exit(1)
		}
		fmt.Println("Plugin host reloaded.")

	default:
		_ = pluginrt.PresetAll
		fmt.Fprintf(os.Stderr, "Unknown plugin subcommand %q\n\n", sub)
		printPluginUsage()
		os.Exit(2)
	}
}

func printPluginUsage() {
	fmt.Println(`Usage:
  localmcp plugin list [--json]
  localmcp plugin builtin [--preset all|essentials] [--enable <id>] [--disable <id>]
  localmcp plugin init <starter-tools | starter-guard | starter-dashboard>
  localmcp plugin add <local-path | github:owner/repo | npm-package>
  localmcp plugin enable <spec-or-short-name>
  localmcp plugin disable <spec-or-short-name>
  localmcp plugin options <spec-or-short-name> '<json-object>'
  localmcp plugin remove <spec-or-short-name>
  localmcp plugin reload`)
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
