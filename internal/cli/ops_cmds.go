package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	gitad "github.com/yasn77/gobag/internal/adapters/git"
	"github.com/yasn77/gobag/internal/adapters/helm"
	"github.com/yasn77/gobag/internal/adapters/npm"
	"github.com/yasn77/gobag/internal/adapters/oci"
	"github.com/yasn77/gobag/internal/adapters/pypi"
	"github.com/yasn77/gobag/internal/adapters/raw"
	"github.com/yasn77/gobag/internal/adapters/releases"
	"github.com/yasn77/gobag/internal/adapters/terraform"
	"github.com/yasn77/gobag/internal/helper"
	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/skills"
	"github.com/yasn77/gobag/internal/ui"
)

func (a *App) newServeCmd() *cobra.Command {
	var listen, tlsCert, tlsKey string
	var offline, noOffline, onlineFlag bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the gobag portable registry HTTP server",
		Long:  "Starts the gobag portable registry HTTP server. Offline mode (--offline) is enabled by default so no upstream requests are ever made onsite. Pass --no-offline to enable live pull-through caching that fetches cache misses from upstream registries and stores them in the bag.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			online, err := resolveOnlineMode(cmd, offline, noOffline, onlineFlag)
			if err != nil {
				return err
			}
			opened, err := a.openBag(!online)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			th := a.theme()
			srv := server.New(opened.Store, server.Options{
				ListenAddr: listen,
				Online:     online,
				TLSCert:    tlsCert,
				TLSKey:     tlsKey,
				OnRequest: func(status int, eco, method, reqPath string, dur time.Duration, hit, cached bool) {
					switch {
					case cached:
						th.PrintInfo("[%s] CACHED %s %s -> %d (%s)", eco, method, reqPath, status, dur.Round(time.Millisecond))
					case hit:
						th.PrintSuccess("[%s] HIT %s %s -> %d (%s)", eco, method, reqPath, status, dur.Round(time.Millisecond))
					default:
						th.PrintWarn("[%s] MISS %s %s -> %d (%s)", eco, method, reqPath, status, dur.Round(time.Millisecond))
					}
				},
			}, a.defaultAdapters()...)

			addr, err := srv.Start()
			if err != nil {
				return err
			}
			mode := "offline (strict air-gap)"
			if online {
				mode = "pull-through cache (--no-offline)"
			}
			th.Header("gobag registry server", fmt.Sprintf("http://%s · %s", addr, mode))
			th.PrintInfo("Bag: %s", a.BagPath)
			th.PrintInfo("Press Ctrl+C to stop")

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			<-ctx.Done()

			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return srv.Shutdown(shutCtx)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:8080", "Address to listen on")
	cmd.Flags().BoolVar(&offline, "offline", true, "Serve strictly from the local bag without contacting upstream registries (default)")
	cmd.Flags().BoolVar(&noOffline, "no-offline", false, "Disable offline mode and pull-through cache misses from upstream into the bag")
	cmd.Flags().BoolVar(&onlineFlag, "online", false, "Alias for --no-offline (enable live pull-through caching)")
	cmd.Flags().StringVar(&tlsCert, "tls-cert", "", "Optional TLS certificate PEM path")
	cmd.Flags().StringVar(&tlsKey, "tls-key", "", "Optional TLS private key PEM path")
	return cmd
}

func (a *App) newSyncCmd() *cobra.Command {
	var file string
	var platforms []string
	var refresh bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Synchronize a declarative gobag.yaml manifest into the bag",
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := manifest.Load(file)
			if err != nil {
				return err
			}
			if len(platforms) > 0 {
				m.Platforms = make([]string, len(platforms))
				for i, p := range platforms {
					m.Platforms[i] = manifest.NormalizePlatform(p)
				}
			}

			opened, err := a.openBag(false)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			th := a.theme()
			th.Header("gobag sync", fmt.Sprintf("%s -> %s (platforms: %s)", file, a.BagPath, strings.Join(m.Platforms, ", ")))

			synced := 0
			wrap := func(r io.Reader, total int64, label string) io.Reader {
				if a.Format != "table" {
					return r
				}
				pb := th.NewProgressBar(label, total, true)
				return &finishOnEOFReader{r: ui.NewProgressReader(r, pb, ""), pb: pb}
			}

			for _, lf := range m.PyPI.Lockfiles {
				arts, err := pypi.PullUVLock(cmd.Context(), opened.Store, lf, pypi.PullOptions{
					Upstream:  m.PyPI.Upstream,
					Platforms: m.Platforms,
					Refresh:   refresh,
					WrapRead:  wrap,
				})
				if err != nil {
					return err
				}
				synced += len(arts)
				th.PrintSuccess("pypi lockfile %s (%d file(s))", lf, len(arts))
			}
			for _, spec := range m.PyPI.Packages {
				arts, err := pypi.PullPackage(cmd.Context(), opened.Store, pypi.PullOptions{
					Upstream:  m.PyPI.Upstream,
					Spec:      spec,
					Platforms: m.Platforms,
					Refresh:   refresh,
					WrapRead:  wrap,
				})
				if err != nil {
					return err
				}
				synced += len(arts)
				th.PrintSuccess("pypi %s (%d file(s))", spec, len(arts))
			}

			for _, lf := range m.NPM.Lockfiles {
				arts, err := npm.PullPackageLock(cmd.Context(), opened.Store, lf, npm.PullOptions{
					Upstream:  m.NPM.Upstream,
					Platforms: m.Platforms,
					Refresh:   refresh,
					WrapRead:  wrap,
				})
				if err != nil {
					return err
				}
				synced += len(arts)
				th.PrintSuccess("npm lockfile %s (%d tarball(s))", lf, len(arts))
			}
			for _, spec := range m.NPM.Packages {
				arts, err := npm.PullPackage(cmd.Context(), opened.Store, npm.PullOptions{
					Upstream:  m.NPM.Upstream,
					Spec:      spec,
					Platforms: m.Platforms,
					Refresh:   refresh,
					WrapRead:  wrap,
				})
				if err != nil {
					return err
				}
				synced += len(arts)
				th.PrintSuccess("npm %s (%d tarball(s))", spec, len(arts))
			}

			for _, lf := range m.Terraform.Lockfiles {
				specs, err := terraform.ParseLockfile(lf)
				if err != nil {
					return err
				}
				for _, sp := range specs {
					arts, err := terraform.PullProvider(cmd.Context(), opened.Store, terraform.PullProviderOptions{
						Source:    sp.Source,
						Version:   sp.Version,
						Platforms: m.Platforms,
						Refresh:   refresh,
						WrapRead:  wrap,
					})
					if err != nil {
						return err
					}
					synced += len(arts)
					th.PrintSuccess("terraform provider %s@%s (%d platform(s))", sp.Source, sp.Version, len(arts))
				}
			}
			for _, sp := range m.Terraform.Providers {
				plats := sp.Platforms
				if len(plats) == 0 {
					plats = m.Platforms
				}
				arts, err := terraform.PullProvider(cmd.Context(), opened.Store, terraform.PullProviderOptions{
					Source:    sp.Source,
					Version:   sp.Version,
					Platforms: plats,
					Refresh:   refresh,
					WrapRead:  wrap,
				})
				if err != nil {
					return err
				}
				synced += len(arts)
				th.PrintSuccess("terraform provider %s@%s (%d platform(s))", sp.Source, sp.Version, len(arts))
			}
			for _, mod := range m.Terraform.Modules {
				art, err := terraform.PullModule(cmd.Context(), opened.Store, terraform.PullModuleOptions{
					Source:  mod.Source,
					Version: mod.Version,
					Refresh: refresh,
				})
				if err != nil {
					return err
				}
				synced++
				th.PrintSuccess("terraform module %s@%s", art.Name, art.Version)
			}

			for _, lf := range m.Helm.Lockfiles {
				charts, err := helm.ParseChartLock(lf)
				if err != nil {
					return err
				}
				m.Helm.Charts = append(m.Helm.Charts, charts...)
			}
			for _, ch := range m.Helm.Charts {
				if ch.Ref != "" {
					ref := strings.TrimPrefix(ch.Ref, "oci://")
					lastSlash := strings.LastIndex(ref, "/")
					if ch.Version != "" && !strings.Contains(ref[lastSlash+1:], ":") {
						ref += ":" + ch.Version
					}
					arts, err := oci.PullImage(cmd.Context(), opened.Store, oci.PullOptions{Ref: ref, Platforms: m.Platforms, Refresh: refresh})
					if err != nil {
						return err
					}
					synced += len(arts)
					th.PrintSuccess("helm oci %s (%d blob(s))", ref, len(arts))
					continue
				}
				art, err := helm.PullChart(cmd.Context(), opened.Store, helm.PullOptions{Spec: ch, Refresh: refresh, WrapRead: wrap})
				if err != nil {
					return err
				}
				synced++
				th.PrintSuccess("helm chart %s@%s", art.Name, art.Version)
			}

			for _, img := range m.OCI.Images {
				arts, err := oci.PullImage(cmd.Context(), opened.Store, oci.PullOptions{Ref: img, Platforms: m.Platforms, Refresh: refresh})
				if err != nil {
					return err
				}
				synced += len(arts)
				th.PrintSuccess("oci image %s (%d object(s))", img, len(arts))
			}

			for _, repo := range m.Git.Repos {
				art, err := gitad.PullRepo(cmd.Context(), opened.Store, gitad.PullOptions{URL: repo.URL, Refs: repo.Refs, Refresh: refresh})
				if err != nil {
					return err
				}
				synced++
				th.PrintSuccess("git repo %s -> %s", art.Name, art.ServePath)
			}

			for _, entry := range m.GitHubReleases {
				arts, err := releases.Pull(cmd.Context(), opened.Store, releases.PullOptions{
					Entry:     entry,
					Platforms: m.Platforms,
					Refresh:   refresh,
					WrapRead:  wrap,
				})
				if err != nil {
					return err
				}
				synced += len(arts)
				for _, art := range arts {
					th.PrintSuccess("release %s@%s (%s) -> %s", art.Name, art.Version, art.Platform, art.Filename)
				}
			}

			for _, entry := range m.URLs {
				art, downloaded, err := raw.Pull(cmd.Context(), opened.Store, raw.PullOptions{
					Entry:    entry,
					Refresh:  refresh,
					WrapRead: wrap,
				})
				if err != nil {
					return err
				}
				synced++
				status := "cached"
				if downloaded {
					status = "downloaded"
				}
				th.PrintSuccess("url [%s] %s -> %s (%s)", status, art.Name, art.ServePath, ui.HumanBytes(art.SizeBytes))
			}

			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{"synced": synced, "bag": a.BagPath})
			}
			th.PrintSuccess("Sync complete (%d artefact(s) ready)", synced)
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "gobag.yaml", "Path to declarative gobag.yaml manifest")
	cmd.Flags().StringSliceVar(&platforms, "platform", nil, "Override target platforms (e.g. linux/amd64,darwin/arm64,windows/amd64)")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "Re-fetch mutable entries even if already cached")
	return cmd
}

type finishOnEOFReader struct {
	r  io.Reader
	pb *ui.ProgressBar
}

func (f *finishOnEOFReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err == io.EOF {
		f.pb.Finish("stored")
	}
	return n, err
}

func (a *App) newAddCmd() *cobra.Command {
	addCmd := &cobra.Command{
		Use:   "add",
		Short: "Add a single artefact to the bag (release, url)",
	}

	var platforms, match []string
	var tag string
	var refresh bool
	relCmd := &cobra.Command{
		Use:   "release <github-url-or-owner/repo>",
		Short: "Pull binary assets from a GitHub Release (latest or pinned tag)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opened, err := a.openBag(false)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			entry := manifest.GitHubReleaseEntry{Tag: tag, Match: match, Platforms: platforms}
			if strings.HasPrefix(args[0], "http://") || strings.HasPrefix(args[0], "https://") {
				entry.URL = args[0]
			} else {
				entry.Repo = args[0]
			}
			if len(platforms) == 0 {
				platforms = []string{manifest.DefaultPlatform()}
			}
			arts, err := releases.Pull(cmd.Context(), opened.Store, releases.PullOptions{
				Entry:     entry,
				Platforms: platforms,
				Refresh:   refresh,
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(arts)
			}
			th := a.theme()
			for _, art := range arts {
				th.PrintSuccess("Stored %s@%s (%s) -> %s (%s)", art.Name, art.Version, art.Platform, art.ServePath, ui.HumanBytes(art.SizeBytes))
			}
			return nil
		},
	}
	relCmd.Flags().StringSliceVar(&platforms, "platform", nil, "Target platforms (e.g. linux/amd64,windows/amd64)")
	relCmd.Flags().StringSliceVar(&match, "match", nil, "Optional asset filename glob filters")
	relCmd.Flags().StringVar(&tag, "tag", "", "Specific release tag (defaults to latest)")
	relCmd.Flags().BoolVar(&refresh, "refresh", false, "Re-fetch even if already cached")

	var alias, sha string
	urlCmd := &cobra.Command{
		Use:   "url <http-url>",
		Short: "Pull a direct URL file or binary into the bag",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opened, err := a.openBag(false)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			art, _, err := raw.Pull(cmd.Context(), opened.Store, raw.PullOptions{
				Entry:   manifest.URLEntry{URL: args[0], As: alias, SHA256: sha},
				Refresh: refresh,
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(art)
			}
			a.theme().PrintSuccess("Stored %s -> %s (%s)", art.Name, art.ServePath, ui.HumanBytes(art.SizeBytes))
			return nil
		},
	}
	urlCmd.Flags().StringVar(&alias, "as", "", "Friendly alias path served under /files/<alias>")
	urlCmd.Flags().StringVar(&sha, "sha256", "", "Expected SHA-256 digest for integrity verification")
	urlCmd.Flags().BoolVar(&refresh, "refresh", false, "Re-fetch even if already cached")

	var pypiUpstream, npmUpstream string
	pypiCmd := &cobra.Command{
		Use:   "pypi <package-spec>",
		Short: "Pull a Python package from PyPI for the target platforms",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opened, err := a.openBag(false)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()
			if len(platforms) == 0 {
				platforms = []string{manifest.DefaultPlatform()}
			}
			arts, err := pypi.PullPackage(cmd.Context(), opened.Store, pypi.PullOptions{
				Upstream:  pypiUpstream,
				Spec:      args[0],
				Platforms: platforms,
				Refresh:   refresh,
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(arts)
			}
			th := a.theme()
			for _, art := range arts {
				th.PrintSuccess("Stored pypi %s==%s (%s) -> %s", art.Name, art.Version, art.Platform, art.Filename)
			}
			return nil
		},
	}
	pypiCmd.Flags().StringSliceVar(&platforms, "platform", nil, "Target platforms")
	pypiCmd.Flags().StringVar(&pypiUpstream, "upstream", pypi.DefaultUpstream, "PyPI Simple API upstream URL")
	pypiCmd.Flags().BoolVar(&refresh, "refresh", false, "Re-fetch even if already cached")

	npmCmd := &cobra.Command{
		Use:   "npm <package-spec>",
		Short: "Pull an npm package (and platform-matching optionalDependencies)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opened, err := a.openBag(false)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()
			if len(platforms) == 0 {
				platforms = []string{manifest.DefaultPlatform()}
			}
			arts, err := npm.PullPackage(cmd.Context(), opened.Store, npm.PullOptions{
				Upstream:  npmUpstream,
				Spec:      args[0],
				Platforms: platforms,
				Refresh:   refresh,
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(arts)
			}
			th := a.theme()
			for _, art := range arts {
				th.PrintSuccess("Stored npm %s@%s (%s) -> %s", art.Name, art.Version, art.Platform, art.Filename)
			}
			return nil
		},
	}
	npmCmd.Flags().StringSliceVar(&platforms, "platform", nil, "Target platforms")
	npmCmd.Flags().StringVar(&npmUpstream, "upstream", npm.DefaultUpstream, "npm registry upstream URL")
	npmCmd.Flags().BoolVar(&refresh, "refresh", false, "Re-fetch even if already cached")

	addCmd.AddCommand(relCmd, urlCmd, pypiCmd, npmCmd)
	return addCmd
}

func (a *App) newDoctorCmd() *cobra.Command {
	var addr string
	var checkBag bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose local tools, environment wiring, conflicting configs, and bag health",
		RunE: func(cmd *cobra.Command, _ []string) error {
			bagPath := ""
			if checkBag {
				bagPath = a.BagPath
			}
			report := helper.RunDoctor(cmd.Context(), helper.DoctorOptions{
				BagPath:    bagPath,
				ServerAddr: addr,
			})
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(report)
			}
			th := a.theme()
			th.Header("gobag doctor", fmt.Sprintf("%d pass · %d warn · %d fail", report.Passed, report.Warned, report.Failed))
			rows := make([][]string, 0, len(report.Checks))
			for _, c := range report.Checks {
				badge := string(c.Status)
				switch c.Status {
				case helper.StatusPass:
					badge = th.BadgePass.Render("PASS")
				case helper.StatusWarn:
					badge = th.BadgeWarn.Render("WARN")
				case helper.StatusFail:
					badge = th.BadgeFail.Render("FAIL")
				}
				rows = append(rows, []string{badge, c.Category, c.Name, c.Detail, c.Hint})
			}
			th.PrintTable([]string{"Status", "Category", "Check", "Detail", "Hint"}, rows)
			if report.Failed > 0 {
				return fmt.Errorf("doctor found %d failing check(s)", report.Failed)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "Optional running gobag server address to probe (e.g. http://127.0.0.1:8080)")
	cmd.Flags().BoolVar(&checkBag, "check-bag", true, "Verify the configured --bag directory or archive")
	return cmd
}

func (a *App) newSkillsCmd() *cobra.Command {
	var agent, scope, customDir string
	skillsCmd := &cobra.Command{
		Use:   "skills",
		Short: "Manage AI agent skills so coding agents know how to use gobag",
	}
	skillsCmd.PersistentFlags().StringVar(&agent, "agent", "all", "Target agent preset: all, agents, claude, opencode, codex")
	skillsCmd.PersistentFlags().StringVar(&scope, "scope", "user", "Installation scope: user or project")
	skillsCmd.PersistentFlags().StringVar(&customDir, "dir", "", "Custom skills root directory")

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List AI agent skill installation targets and status",
		RunE: func(_ *cobra.Command, _ []string) error {
			targets, err := skills.ResolveTargets(agent, scope, customDir, "", "")
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(targets)
			}
			th := a.theme()
			th.Header("AI Agent Skills", fmt.Sprintf("scope: %s", scope))
			rows := make([][]string, 0, len(targets))
			for _, t := range targets {
				status := "not installed"
				if t.Installed && t.UpToDate {
					status = "installed (up to date)"
				} else if t.Installed {
					status = "update available"
				}
				rows = append(rows, []string{t.Agent, t.Scope, status, t.SkillFile})
			}
			th.PrintTable([]string{"Agent", "Scope", "Status", "Path"}, rows)
			return nil
		},
	}

	installCmd := &cobra.Command{
		Use:   "install",
		Short: "Install the embedded gobag skill for AI coding agents",
		RunE: func(_ *cobra.Command, _ []string) error {
			targets, err := skills.ResolveTargets(agent, scope, customDir, "", "")
			if err != nil {
				return err
			}
			installed, err := skills.Install(targets)
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(installed)
			}
			th := a.theme()
			for _, t := range installed {
				th.PrintSuccess("Installed gobag skill (%s) -> %s", t.Agent, t.SkillFile)
			}
			return nil
		},
	}

	updateCmd := &cobra.Command{
		Use:   "update",
		Short: "Update already-installed gobag skills to the current binary version",
		RunE: func(_ *cobra.Command, _ []string) error {
			targets, err := skills.ResolveTargets(agent, scope, customDir, "", "")
			if err != nil {
				return err
			}
			updated, err := skills.Update(targets)
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(updated)
			}
			th := a.theme()
			if len(updated) == 0 {
				th.PrintInfo("All installed gobag skills are already up to date")
				return nil
			}
			for _, t := range updated {
				th.PrintSuccess("Updated gobag skill (%s) -> %s", t.Agent, t.SkillFile)
			}
			return nil
		},
	}

	removeCmd := &cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm", "uninstall"},
		Short:   "Remove installed gobag skills",
		RunE: func(_ *cobra.Command, _ []string) error {
			targets, err := skills.ResolveTargets(agent, scope, customDir, "", "")
			if err != nil {
				return err
			}
			removed, err := skills.Remove(targets)
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(removed)
			}
			th := a.theme()
			if len(removed) == 0 {
				th.PrintInfo("No installed gobag skills found to remove")
				return nil
			}
			for _, t := range removed {
				th.PrintSuccess("Removed gobag skill (%s) from %s", t.Agent, t.Dir)
			}
			return nil
		},
	}

	skillsCmd.AddCommand(listCmd, installCmd, updateCmd, removeCmd)
	return skillsCmd
}
