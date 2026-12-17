package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	gitad "github.com/yasn77/gobag/internal/adapters/git"
	"github.com/yasn77/gobag/internal/adapters/helm"
	"github.com/yasn77/gobag/internal/adapters/npm"
	"github.com/yasn77/gobag/internal/adapters/oci"
	"github.com/yasn77/gobag/internal/adapters/pypi"
	"github.com/yasn77/gobag/internal/adapters/raw"
	"github.com/yasn77/gobag/internal/adapters/releases"
	"github.com/yasn77/gobag/internal/adapters/terraform"
	"github.com/yasn77/gobag/internal/archive"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/ui"
	"github.com/yasn77/gobag/internal/version"
	"gopkg.in/yaml.v3"
)

// App holds shared CLI state and I/O streams (for testability).
type App struct {
	Out     io.Writer
	Err     io.Writer
	BagPath string
	Format  string
	NoColor bool
}

// NewRootCmd constructs the root Cobra command with all registered subcommands.
func NewRootCmd(out, errOut io.Writer) *cobra.Command {
	if out == nil {
		out = os.Stdout
	}
	if errOut == nil {
		errOut = os.Stderr
	}
	app := &App{
		Out:     out,
		Err:     errOut,
		BagPath: "./gobag-data",
		Format:  "table",
	}

	root := &cobra.Command{
		Use:           "gobag",
		Short:         "Portable offline dependency registry and artefact bag for air-gapped environments",
		Long:          "gobag captures and serves dependencies (PyPI/uv, npm, Terraform, Helm, OCI, Git, GitHub Releases, and direct URLs) as a portable bag or runnable OCI image without intercepting client internal traffic.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.PersistentFlags().StringVar(&app.BagPath, "bag", envDefault("GOBAG_BAG", "./gobag-data"), "Path to bag directory or packed archive (.tar.zst/.tar.gz/.gobag)")
	root.PersistentFlags().StringVar(&app.Format, "format", "table", "Output format: table, json, yaml")
	root.PersistentFlags().BoolVar(&app.NoColor, "no-color", os.Getenv("NO_COLOR") != "", "Disable ANSI colour styling")

	root.AddCommand(
		app.newVersionCmd(),
		app.newServeCmd(),
		app.newSyncCmd(),
		app.newAddCmd(),
		app.newLsCmd(),
		app.newInspectCmd(),
		app.newSizeCmd(),
		app.newRmCmd(),
		app.newGCCmd(),
		app.newVerifyCmd(),
		app.newDiffCmd(),
		app.newMergeCmd(),
		app.newMissesCmd(),
		app.newExportCmd(),
		app.newPackCmd(),
		app.newUnpackCmd(),
		app.newDoctorCmd(),
		app.newSkillsCmd(),
		app.newEnvCmd(),
		app.newSetupCmd(),
		app.newRunCmd(),
		app.newHydrateCmd(),
		app.newTUICmd(),
	)

	return root
}

func (a *App) theme() *ui.Theme {
	return ui.New(a.Out, a.Err, a.NoColor)
}

func (a *App) writeStructured(v any) error {
	switch a.Format {
	case "json":
		enc := json.NewEncoder(a.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	case "yaml":
		data, err := yaml.Marshal(v)
		if err != nil {
			return err
		}
		_, err = a.Out.Write(data)
		return err
	default:
		return fmt.Errorf("unsupported structured format %q", a.Format)
	}
}

func (a *App) openBag(readOnly bool) (*archive.OpenedBag, error) {
	// Write extraction progress to Err so stdout stays clean for eval/json/run pipelines.
	th := ui.New(a.Err, a.Err, a.NoColor)
	var pb *ui.ProgressBar
	var onBytes func(written, total int64)
	if archive.IsArchive(a.BagPath) && readOnly {
		onBytes = func(written, total int64) {
			if pb == nil {
				pb = th.NewProgressBar("Extracting bag", total, true)
			}
			pb.Set(written, a.BagPath)
		}
	}
	opened, err := archive.OpenBag(a.BagPath, readOnly, onBytes)
	if pb != nil {
		if err == nil {
			pb.Finish("ready")
		}
	}
	return opened, err
}

func (a *App) defaultAdapters() []server.Adapter {
	return []server.Adapter{
		pypi.NewAdapter(""),
		npm.NewAdapter(""),
		terraform.NewAdapter(),
		gitad.NewAdapter(),
		helm.NewAdapter(),
		oci.NewAdapter(),
		releases.NewAdapter(),
		raw.NewRawAdapter(),
		raw.NewFilesAdapter(),
	}
}

func (a *App) newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print gobag version and build metadata",
		RunE: func(_ *cobra.Command, _ []string) error {
			info := version.Current()
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(info)
			}
			th := a.theme()
			th.PrintCard("gobag", []ui.KV{
				{Key: "Version", Value: info.Version},
				{Key: "Commit", Value: info.Commit},
				{Key: "Built", Value: info.Date},
				{Key: "Runtime", Value: fmt.Sprintf("%s (%s/%s)", info.GoVersion, info.OS, info.Arch)},
			})
			return nil
		},
	}
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func resolveOnlineMode(cmd *cobra.Command, offline, noOffline, online bool) (bool, error) {
	offlineSet := cmd.Flags().Changed("offline")
	if offlineSet && offline && noOffline {
		return false, fmt.Errorf("cannot specify both --offline and --no-offline")
	}
	if offlineSet && offline && online {
		return false, fmt.Errorf("cannot specify both --offline and --online")
	}
	if noOffline || online {
		return true, nil
	}
	if offlineSet && !offline {
		return true, nil
	}
	return false, nil
}
