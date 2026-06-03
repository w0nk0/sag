package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

type rootConfig struct {
	APIKey     string
	APIKeyFile string
	BaseURL    string
	Provider   string
}

var (
	cfg         rootConfig
	versionFlag bool
	rootCmd     = &cobra.Command{
		Use:     "sag",
		Short:   "🗣️ Terminal TTS with ElevenLabs and Edge voices",
		Long:    "Command-line TTS with macOS-style ergonomics. Call it like macOS 'say': if you skip the subcommand, text args are passed to 'speak' (e.g. `sag \"Hello\"`).\n\nProviders: `elevenlabs` (API key required, more controls) and `edge` (free Microsoft Edge voices, no API key).\nTip: run `sag prompting` for ElevenLabs prompting tips.\nModels: `eleven_v3` (default), `eleven_multilingual_v2` (stable), `eleven_flash_v2_5` (fast/cheap), `eleven_turbo_v2_5` (balanced).",
		Example: "  sag \"Hi Peter\"\n  sag --provider edge \"Hello from Edge\"\n  echo 'piped input' | sag\n  sag speak -v Roger --rate 200 \"Faster speech\"\n  sag prompting",
		Version: "0.3.0",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if versionFlag {
				fmt.Println(cmd.Root().Name(), cmd.Root().Version)
				os.Exit(0)
			}
			return nil
		},
	}
)

// Execute is the entry point from main.
func Execute() {
	maybeDefaultToSpeak()
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func init() {
	rootCmd.PersistentFlags().StringVar(&cfg.Provider, "provider", "", "TTS provider: elevenlabs or edge (or SAG_PROVIDER)")
	rootCmd.PersistentFlags().StringVar(&cfg.APIKey, "api-key", "", "ElevenLabs API key (or ELEVENLABS_API_KEY)")
	rootCmd.PersistentFlags().StringVar(&cfg.APIKeyFile, "api-key-file", "", "Read ElevenLabs API key from file (or ELEVENLABS_API_KEY_FILE)")
	rootCmd.PersistentFlags().StringVar(&cfg.BaseURL, "base-url", "https://api.elevenlabs.io", "Override ElevenLabs API base URL")
	rootCmd.PersistentFlags().BoolVarP(&versionFlag, "version", "V", false, "Print version and exit")
}

// maybeDefaultToSpeak injects the "speak" subcommand when the user calls `sag` like macOS `say`.
func maybeDefaultToSpeak() {
	if len(os.Args) <= 1 {
		// Still default to speak if stdin has piped data
		if !isStdinTTY() {
			os.Args = append(os.Args, "speak")
		}
		return
	}

	// npm/pnpm pass-through typically prefixes args with "--"; drop it so flags still parse.
	if os.Args[1] == "--" {
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
		if len(os.Args) <= 1 {
			return
		}
	}

	rootFlagArgs, rest := splitLeadingRootFlags(os.Args[1:])
	if len(rest) == 0 {
		return
	}

	first := rest[0]
	if isKnownSubcommand(first) || isCobraBuiltin(first) || first == "-h" || first == "--help" {
		return
	}
	os.Args = append([]string{os.Args[0]}, rootFlagArgs...)
	os.Args = append(os.Args, "speak")
	os.Args = append(os.Args, rest...)
}

func isCobraBuiltin(name string) bool {
	name = strings.ToLower(name)
	return name == "help" || name == "completion"
}

func isKnownSubcommand(name string) bool {
	name = strings.ToLower(name)
	for _, cmd := range rootCmd.Commands() {
		if cmd.Name() == name {
			return true
		}
		for _, a := range cmd.Aliases {
			if a == name {
				return true
			}
		}
	}
	return false
}

func splitLeadingRootFlags(args []string) ([]string, []string) {
	prefix := make([]string, 0, len(args))
	i := 0
	for i < len(args) {
		arg := args[i]
		switch {
		case arg == "--provider" || arg == "--api-key" || arg == "--api-key-file" || arg == "--base-url":
			prefix = append(prefix, arg)
			if i+1 >= len(args) {
				return prefix, nil
			}
			prefix = append(prefix, args[i+1])
			i += 2
		case strings.HasPrefix(arg, "--provider=") || strings.HasPrefix(arg, "--api-key=") || strings.HasPrefix(arg, "--api-key-file=") || strings.HasPrefix(arg, "--base-url="):
			prefix = append(prefix, arg)
			i++
		case arg == "-V" || arg == "--version":
			prefix = append(prefix, arg)
			i++
		default:
			return prefix, args[i:]
		}
	}
	return prefix, args[i:]
}
