package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/yasn77/gobag/internal/adapters/helm"
	"github.com/yasn77/gobag/internal/adapters/terraform"
	"github.com/yasn77/gobag/internal/helper"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/ui"
)

func (a *App) newEnvCmd() *cobra.Command {
	var addr, shell, configDir string
	cmd := &cobra.Command{
		Use:   "env",
		Short: "Print shell environment exports to wire uv, pip, npm, Terraform, Helm, and Git to gobag",
		RunE: func(_ *cobra.Command, _ []string) error {
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			if configDir == "" {
				home, _ := os.UserHomeDir()
				configDir = filepath.Join(home, ".config", "gobag", "env")
			}
			te, err := helper.BuildToolEnv(helper.EnvOptions{
				Addr:         addr,
				ConfigDir:    configDir,
				Store:        opened.Store,
				ExistingNoPx: os.Getenv("NO_PROXY"),
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(te.Vars)
			}
			_, err = fmt.Fprint(a.Out, helper.FormatExports(shell, te.Vars))
			return err
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "http://127.0.0.1:8080", "Address of the running gobag registry server")
	cmd.Flags().StringVar(&shell, "shell", "", "Target shell: bash, zsh, fish, powershell (auto-detected if omitted)")
	cmd.Flags().StringVar(&configDir, "config-dir", "", "Directory where generated tool config files are written")
	return cmd
}

func (a *App) newSetupCmd() *cobra.Command {
	var addr, configDir string
	cmd := &cobra.Command{
		Use:   "setup [uv|npm|terraform|helm|git|all]",
		Short: "Generate local tool configurations and print setup instructions",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			tool := "all"
			if len(args) == 1 {
				tool = args[0]
			}
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			if configDir == "" {
				home, _ := os.UserHomeDir()
				configDir = filepath.Join(home, ".config", "gobag", "env")
			}
			te, err := helper.BuildToolEnv(helper.EnvOptions{
				Addr:         addr,
				ConfigDir:    configDir,
				Store:        opened.Store,
				ExistingNoPx: os.Getenv("NO_PROXY"),
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(te)
			}
			th := a.theme()
			th.Header("gobag setup", fmt.Sprintf("tool: %s · addr: %s", tool, addr))
			th.PrintCard("Generated Configs", []ui.KV{
				{Key: "Terraform RC", Value: te.TerraformRCPath},
				{Key: "Helm Repos", Value: te.HelmReposPath},
				{Key: "Helm Cache", Value: te.HelmCacheDir},
			})
			_, err = fmt.Fprint(a.Out, helper.SetupInstructions(tool, addr, te))
			return err
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "http://127.0.0.1:8080", "Address of the gobag registry server")
	cmd.Flags().StringVar(&configDir, "config-dir", "", "Directory where generated tool config files are written")
	return cmd
}

func (a *App) newRunCmd() *cobra.Command {
	var addr, shell string
	var offline, noOffline, onlineFlag bool
	cmd := &cobra.Command{
		Use:     "run [-- <command> [args...]]",
		Aliases: []string{"shell"},
		Short:   "Run a command or interactive subshell with gobag wired automatically (supports bag directories and packed archives)",
		Long:    "Starts an ephemeral local gobag registry (automatically extracting packed archives to a temporary directory and cleaning up on exit), configures tool environment variables, and executes the specified command—or launches an interactive subshell when no command is given. Runs strictly offline (--offline) by default; pass --no-offline against a bag directory to capture packages live as tools download them.",
		RunE: func(cmd *cobra.Command, args []string) error {
			online, err := resolveOnlineMode(cmd, offline, noOffline, onlineFlag)
			if err != nil {
				return err
			}
			opened, err := a.openBag(!online)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			tmpCfg, err := os.MkdirTemp("", "gobag-run-cfg-*")
			if err != nil {
				return err
			}
			defer func() { _ = os.RemoveAll(tmpCfg) }()

			serverAddr := addr
			var srv *server.Server
			if serverAddr == "" {
				srv = server.New(opened.Store, server.Options{
					ListenAddr: "127.0.0.1:0",
					Online:     online,
				}, a.defaultAdapters()...)
				bound, err := srv.Start()
				if err != nil {
					return err
				}
				serverAddr = "http://" + bound
				defer func() {
					shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					_ = srv.Shutdown(shutCtx)
				}()
			}

			tfMirrorDir := filepath.Join(tmpCfg, "tf-mirror")
			_, _ = terraform.ExportFilesystemMirror(opened.Store, tfMirrorDir)

			te, err := helper.BuildToolEnv(helper.EnvOptions{
				Addr:         serverAddr,
				ConfigDir:    tmpCfg,
				Store:        opened.Store,
				TFFSMirror:   tfMirrorDir,
				ExistingNoPx: os.Getenv("NO_PROXY"),
			})
			if err != nil {
				return err
			}

			th := a.theme()
			if len(args) == 0 {
				mode := "offline (strict air-gap)"
				if online {
					mode = "pull-through cache (--no-offline)"
				}
				th.Header("gobag subshell", fmt.Sprintf("registry: %s · %s · type 'exit' to leave", serverAddr, mode))
			}

			return helper.RunCommandOrSubshell(cmd.Context(), helper.RunOptions{
				Args:   args,
				Env:    te.Vars,
				Stdin:  cmd.InOrStdin(),
				Stdout: a.Out,
				Stderr: a.Err,
				Shell:  shell,
			})
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "Attach to an already running gobag server instead of starting an ephemeral one")
	cmd.Flags().BoolVar(&offline, "offline", true, "Serve strictly from the local bag without contacting upstream registries (default)")
	cmd.Flags().BoolVar(&noOffline, "no-offline", false, "Disable offline mode and pull-through cache misses from upstream into the bag")
	cmd.Flags().BoolVar(&onlineFlag, "online", false, "Alias for --no-offline (enable live pull-through caching)")
	cmd.Flags().StringVar(&shell, "shell", "", "Override interactive subshell binary")
	return cmd
}

func (a *App) newHydrateCmd() *cobra.Command {
	var tfMirrorDir string
	cmd := &cobra.Command{
		Use:   "hydrate <project-dir>",
		Short: "Materialize Helm charts/ and Terraform .terraform/modules/ (plus optional local Terraform provider mirror) from the bag",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			projectDir := args[0]
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			chartsN, err := helm.HydrateCharts(opened.Store, projectDir)
			if err != nil {
				return err
			}
			modsN, err := terraform.HydrateModules(opened.Store, projectDir)
			if err != nil {
				return err
			}
			provsN := 0
			if tfMirrorDir != "" {
				provsN, err = terraform.ExportFilesystemMirror(opened.Store, tfMirrorDir)
				if err != nil {
					return err
				}
			}

			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{
					"project":             projectDir,
					"helm_charts":         chartsN,
					"terraform_modules":   modsN,
					"terraform_providers": provsN,
				})
			}
			th := a.theme()
			th.Header("gobag hydrate", projectDir)
			th.PrintSuccess("Materialized %d Helm chart(s), %d Terraform module(s), %d Terraform provider(s)", chartsN, modsN, provsN)
			return nil
		},
	}
	cmd.Flags().StringVar(&tfMirrorDir, "tf-mirror-dir", "", "Optional directory to export Terraform provider filesystem_mirror zips")
	return cmd
}
