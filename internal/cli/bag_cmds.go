package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/yasn77/gobag/internal/archive"
	"github.com/yasn77/gobag/internal/pack"
	"github.com/yasn77/gobag/internal/store"
	"github.com/yasn77/gobag/internal/tui"
	"github.com/yasn77/gobag/internal/ui"
)

func (a *App) newLsCmd() *cobra.Command {
	var eco, search, platform string
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List artefacts stored in the bag",
		RunE: func(_ *cobra.Command, _ []string) error {
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			items, err := opened.Store.List(store.ListFilter{
				Ecosystem: eco,
				Search:    search,
				Platform:  platform,
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(items)
			}
			th := a.theme()
			th.Header("Bag Inventory", fmt.Sprintf("%s (%d artefacts)", a.BagPath, len(items)))
			rows := make([][]string, 0, len(items))
			for _, it := range items {
				rows = append(rows, []string{
					it.ID, it.Ecosystem, it.Name, it.Version, it.Platform, it.Filename, ui.HumanBytes(it.SizeBytes),
				})
			}
			th.PrintTable([]string{"ID", "Ecosystem", "Name", "Version", "Platform", "Filename", "Size"}, rows)
			return nil
		},
	}
	cmd.Flags().StringVar(&eco, "type", "", "Filter by ecosystem (pypi, npm, terraform, helm, oci, git, github_release, url)")
	cmd.Flags().StringVar(&search, "search", "", "Substring filter across name, version, filename, and serve path")
	cmd.Flags().StringVar(&platform, "platform", "", "Filter by platform (e.g. linux/amd64)")
	return cmd
}

func (a *App) newInspectCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "inspect <id-or-name>",
		Aliases: []string{"get"},
		Short:   "Inspect detailed metadata for one artefact",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			art, err := opened.Store.Get(args[0])
			if err != nil {
				return fmt.Errorf("artefact %q not found: %w", args[0], err)
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(art)
			}
			th := a.theme()
			th.PrintCard("Artefact "+art.ID, []ui.KV{
				{Key: "Ecosystem", Value: art.Ecosystem},
				{Key: "Name", Value: art.Name},
				{Key: "Version", Value: art.Version},
				{Key: "Platform", Value: art.Platform},
				{Key: "Filename", Value: art.Filename},
				{Key: "Size", Value: fmt.Sprintf("%s (%d bytes)", ui.HumanBytes(art.SizeBytes), art.SizeBytes)},
				{Key: "SHA-256", Value: art.BlobSHA256},
				{Key: "Serve Path", Value: art.ServePath},
				{Key: "Source URL", Value: art.SourceURL},
				{Key: "Updated", Value: art.UpdatedAt.Format("2006-01-02 15:04:05 UTC")},
			})
			return nil
		},
	}
}

func (a *App) newSizeCmd() *cobra.Command {
	var topN int
	cmd := &cobra.Command{
		Use:     "size",
		Aliases: []string{"stats"},
		Short:   "Show bag size, deduplication savings, and ecosystem breakdown",
		RunE: func(_ *cobra.Command, _ []string) error {
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			st, err := opened.Store.Stats(topN)
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(st)
			}
			th := a.theme()
			th.Header("Bag Storage", a.BagPath)
			th.PrintCard("Summary", []ui.KV{
				{Key: "Artefacts", Value: strconv.FormatInt(st.ArtifactCount, 10)},
				{Key: "Unique Blobs", Value: strconv.FormatInt(st.UniqueBlobs, 10)},
				{Key: "Logical Size", Value: ui.HumanBytes(st.LogicalBytes)},
				{Key: "Disk Size", Value: ui.HumanBytes(st.DiskBytes)},
				{Key: "Dedup Saved", Value: ui.HumanBytes(st.DedupSavedBytes)},
				{Key: "Recorded Misses", Value: strconv.FormatInt(st.MissCount, 10)},
			})
			if len(st.ByEcosystem) > 0 {
				bars := make([]ui.BarItem, 0, len(st.ByEcosystem))
				for _, es := range st.ByEcosystem {
					bars = append(bars, ui.BarItem{
						Label: es.Ecosystem,
						Value: es.TotalBytes,
						Extra: fmt.Sprintf("%d items", es.Count),
					})
				}
				th.PrintBarChart("Storage by Ecosystem", bars, 28)
			}
			if len(st.LargestArtifacts) > 0 {
				rows := make([][]string, 0, len(st.LargestArtifacts))
				for _, it := range st.LargestArtifacts {
					rows = append(rows, []string{it.ID, it.Ecosystem, it.Name, it.Filename, ui.HumanBytes(it.SizeBytes)})
				}
				th.PrintTable([]string{"ID", "Ecosystem", "Name", "Filename", "Size"}, rows)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&topN, "top", 5, "Number of largest artefacts to display")
	return cmd
}

func (a *App) newRmCmd() *cobra.Command {
	var eco string
	var all bool
	cmd := &cobra.Command{
		Use:     "rm [id-or-pattern]",
		Aliases: []string{"delete", "remove"},
		Short:   "Remove artefacts from the bag and reclaim unreferenced blobs",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			opened, err := a.openBag(false)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			pattern := ""
			if len(args) > 0 {
				pattern = args[0]
			}
			deleted, reclaimed, err := opened.Store.Delete(store.DeleteFilter{
				IDOrPattern: pattern,
				Ecosystem:   eco,
				All:         all,
			})
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{"deleted": deleted, "reclaimed_bytes": reclaimed})
			}
			a.theme().PrintSuccess("Removed %d artefact(s), reclaimed %s", deleted, ui.HumanBytes(reclaimed))
			return nil
		},
	}
	cmd.Flags().StringVar(&eco, "type", "", "Restrict deletion to a specific ecosystem")
	cmd.Flags().BoolVar(&all, "all", false, "Remove all matching artefacts")
	return cmd
}

func (a *App) newGCCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "gc",
		Short: "Reclaim orphaned CAS blobs and compact SQLite",
		RunE: func(_ *cobra.Command, _ []string) error {
			opened, err := a.openBag(false)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			removed, reclaimed, err := opened.Store.GC()
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{"removed_blobs": removed, "reclaimed_bytes": reclaimed})
			}
			a.theme().PrintSuccess("Garbage collection complete: removed %d orphaned blob(s), reclaimed %s", removed, ui.HumanBytes(reclaimed))
			return nil
		},
	}
}

func (a *App) newVerifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verify",
		Short: "Verify SHA-256 integrity of all blobs stored in the bag",
		RunE: func(_ *cobra.Command, _ []string) error {
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			th := a.theme()
			var pb *ui.ProgressBar
			res, err := opened.Store.Verify(func(checked, total int, digest string) {
				if a.Format == "table" {
					if pb == nil {
						pb = th.NewProgressBar("Verifying blobs", int64(total), false)
					}
					short := digest
					if len(short) > 12 {
						short = short[:12]
					}
					pb.Set(int64(checked), short)
				}
			})
			if pb != nil {
				pb.Finish("checked")
			}
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				if err := a.writeStructured(res); err != nil {
					return err
				}
			} else {
				th.PrintCard("Verification Report", []ui.KV{
					{Key: "Artefacts", Value: strconv.Itoa(res.CheckedArtifacts)},
					{Key: "Blobs Verified", Value: strconv.Itoa(res.CheckedBlobs)},
					{Key: "Missing Blobs", Value: strconv.Itoa(len(res.MissingBlobs))},
					{Key: "Corrupt Blobs", Value: strconv.Itoa(len(res.CorruptBlobs))},
					{Key: "Orphaned Blobs", Value: strconv.Itoa(len(res.OrphanedBlobs))},
				})
				if res.OK() {
					th.PrintSuccess("Bag integrity verified")
				} else {
					th.PrintError("Bag integrity check failed", "re-sync affected artefacts while online")
				}
			}
			if !res.OK() {
				return fmt.Errorf("bag verification failed: %d missing, %d corrupt blobs", len(res.MissingBlobs), len(res.CorruptBlobs))
			}
			return nil
		},
	}
}

func (a *App) newDiffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "diff <bag-a> <bag-b>",
		Short: "Compare two bags (directories or archives)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			bagA, err := archive.OpenBag(args[0], true, nil)
			if err != nil {
				return err
			}
			defer func() { _ = bagA.Close() }()

			bagB, err := archive.OpenBag(args[1], true, nil)
			if err != nil {
				return err
			}
			defer func() { _ = bagB.Close() }()

			diff, err := bagA.Store.Diff(bagB.Store)
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(diff)
			}
			th := a.theme()
			th.Header("Bag Diff", fmt.Sprintf("%s vs %s", args[0], args[1]))
			var rows [][]string
			for _, it := range diff.OnlyInA {
				rows = append(rows, []string{"- only in A", it.Ecosystem, it.Name, it.Version, it.Filename})
			}
			for _, it := range diff.OnlyInB {
				rows = append(rows, []string{"+ only in B", it.Ecosystem, it.Name, it.Version, it.Filename})
			}
			for _, it := range diff.Changed {
				rows = append(rows, []string{"~ changed", it.Ecosystem, it.Name, it.Version, it.Filename})
			}
			th.PrintTable([]string{"Status", "Ecosystem", "Name", "Version", "Filename"}, rows)
			return nil
		},
	}
}

func (a *App) newMergeCmd() *cobra.Command {
	var outBag string
	cmd := &cobra.Command{
		Use:   "merge <src-bag>...",
		Short: "Merge one or more bags into a destination bag",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if outBag == "" {
				outBag = a.BagPath
			}
			dest, err := archive.OpenBag(outBag, false, nil)
			if err != nil {
				return err
			}
			defer func() { _ = dest.Close() }()

			totalMerged := 0
			for _, srcPath := range args {
				src, err := archive.OpenBag(srcPath, true, nil)
				if err != nil {
					return err
				}
				n, mergeErr := dest.Store.MergeFrom(src.Store)
				_ = src.Close()
				if mergeErr != nil {
					return mergeErr
				}
				totalMerged += n
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{"merged": totalMerged, "destination": outBag})
			}
			a.theme().PrintSuccess("Merged %d artefact(s) into %s", totalMerged, outBag)
			return nil
		},
	}
	cmd.Flags().StringVarP(&outBag, "output", "o", "", "Destination bag directory (defaults to --bag)")
	return cmd
}

func (a *App) newMissesCmd() *cobra.Command {
	var clear bool
	cmd := &cobra.Command{
		Use:   "misses",
		Short: "Inspect or clear recorded offline cache misses",
		RunE: func(_ *cobra.Command, _ []string) error {
			opened, err := a.openBag(!clear)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			if clear {
				if err := opened.Store.ClearMisses(); err != nil {
					return err
				}
				a.theme().PrintSuccess("Cleared recorded misses")
				return nil
			}
			misses, err := opened.Store.ListMisses()
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(misses)
			}
			th := a.theme()
			th.Header("Recorded Offline Misses", fmt.Sprintf("%d entries", len(misses)))
			rows := make([][]string, 0, len(misses))
			for _, m := range misses {
				rows = append(rows, []string{m.Ecosystem, m.Method, m.Path, strconv.FormatInt(m.Count, 10), m.LastSeenAt.Format("2006-01-02 15:04:05")})
			}
			th.PrintTable([]string{"Ecosystem", "Method", "Path", "Count", "Last Seen"}, rows)
			return nil
		},
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "Clear all recorded misses")
	return cmd
}

func (a *App) newExportCmd() *cobra.Command {
	var eco, outDir string
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export stored files/binaries from the bag into a local directory",
		RunE: func(_ *cobra.Command, _ []string) error {
			if outDir == "" {
				return fmt.Errorf("--output directory is required")
			}
			opened, err := a.openBag(true)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()

			items, err := opened.Store.List(store.ListFilter{Ecosystem: eco})
			if err != nil {
				return err
			}
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return err
			}
			for _, it := range items {
				sub := filepath.Join(outDir, it.Ecosystem, strings.ReplaceAll(it.Name, "/", "_"))
				if err := os.MkdirAll(sub, 0o755); err != nil {
					return err
				}
				f, err := opened.Store.OpenBlob(it.BlobSHA256)
				if err != nil {
					return err
				}
				dstPath := filepath.Join(sub, it.Filename)
				out, err := os.Create(dstPath)
				if err != nil {
					_ = f.Close()
					return err
				}
				_, copyErr := io.Copy(out, f)
				_ = f.Close()
				_ = out.Close()
				if copyErr != nil {
					return copyErr
				}
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{"exported": len(items), "output": outDir})
			}
			a.theme().PrintSuccess("Exported %d artefact(s) to %s", len(items), outDir)
			return nil
		},
	}
	cmd.Flags().StringVar(&eco, "type", "", "Filter by ecosystem")
	cmd.Flags().StringVarP(&outDir, "output", "o", "", "Destination directory for exported files")
	return cmd
}

func (a *App) newPackCmd() *cobra.Command {
	var outPath, packFormat, tag, pushRef, baseImage, baseTar, binaryPath, arch, listen string
	cmd := &cobra.Command{
		Use:   "pack",
		Short: "Pack a bag directory into a portable tarball (.tar.zst/.tar.gz) or runnable OCI image",
		RunE: func(cmd *cobra.Command, _ []string) error {
			th := a.theme()
			if strings.EqualFold(packFormat, "oci") {
				if outPath == "" && pushRef == "" {
					outPath = filepath.Base(a.BagPath) + ".oci.tar"
				}
				img, err := pack.BuildOCI(cmd.Context(), pack.OCIOptions{
					BagDir:     a.BagPath,
					Tag:        tag,
					OutputPath: outPath,
					PushRef:    pushRef,
					BaseImage:  baseImage,
					BaseTar:    baseTar,
					BinaryPath: binaryPath,
					Arch:       arch,
					ListenAddr: listen,
				})
				if err != nil {
					return err
				}
				digest, _ := img.Digest()
				if a.Format == "json" || a.Format == "yaml" {
					return a.writeStructured(map[string]any{
						"format": "oci",
						"output": outPath,
						"push":   pushRef,
						"tag":    tag,
						"digest": digest.String(),
					})
				}
				th.PrintSuccess("Built runnable OCI image (%s) digest=%s", firstStr(outPath, pushRef), digest.String())
				if outPath != "" {
					th.PrintInfo("Load & run onsite: docker load -i %s && docker run --rm -p 8080:8080 %s", outPath, firstStr(tag, "gobag-bundle:latest"))
				}
				return nil
			}

			if outPath == "" {
				outPath = filepath.Base(a.BagPath) + ".gobag.tar.zst"
			}
			var pb *ui.ProgressBar
			err := archive.PackTarball(a.BagPath, outPath, func(written, total int64) {
				if a.Format == "table" {
					if pb == nil {
						pb = th.NewProgressBar("Packing bag", total, true)
					}
					pb.Set(written, filepath.Base(outPath))
				}
			})
			if pb != nil && err == nil {
				pb.Finish("packed")
			}
			if err != nil {
				return err
			}
			info, _ := os.Stat(outPath)
			sz := int64(0)
			if info != nil {
				sz = info.Size()
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{"format": "tarball", "archive": outPath, "size_bytes": sz})
			}
			th.PrintSuccess("Packed %s (%s)", outPath, ui.HumanBytes(sz))
			return nil
		},
	}
	cmd.Flags().StringVarP(&outPath, "output", "o", "", "Output path (.tar.zst, .tar.gz, .tar, or .oci.tar)")
	cmd.Flags().StringVar(&packFormat, "pack-format", "tarball", "Bundle format: tarball or oci")
	cmd.Flags().StringVar(&tag, "tag", "gobag-bundle:latest", "OCI image tag (when --pack-format=oci)")
	cmd.Flags().StringVar(&pushRef, "push", "", "Optional remote OCI registry reference to push directly")
	cmd.Flags().StringVar(&baseImage, "base", "", "Optional remote base gobag OCI image (e.g. ghcr.io/yasn77/gobag:latest)")
	cmd.Flags().StringVar(&baseTar, "base-tar", "", "Optional local base gobag OCI tarball")
	cmd.Flags().StringVar(&binaryPath, "binary", "", "Optional static Linux gobag binary to embed at /gobag")
	cmd.Flags().StringVar(&arch, "arch", "amd64", "Target Linux architecture for OCI image (amd64 or arm64)")
	cmd.Flags().StringVar(&listen, "listen", ":8080", "Default listen address inside the runnable OCI container")
	return cmd
}

func (a *App) newTUICmd() *cobra.Command {
	var noSplash bool
	cmd := &cobra.Command{
		Use:     "tui",
		Aliases: []string{"ui"},
		Short:   "Launch the interactive terminal explorer and bag manager",
		RunE: func(_ *cobra.Command, _ []string) error {
			readOnly := archive.IsArchive(a.BagPath)
			opened, err := a.openBag(readOnly)
			if err != nil {
				return err
			}
			defer func() { _ = opened.Close() }()
			return tui.RunWithOptions(opened.Store, a.BagPath, readOnly, tui.Options{NoSplash: noSplash})
		},
	}
	cmd.Flags().BoolVar(&noSplash, "no-splash", false, "Skip the animated startup logo splash screen")
	return cmd
}

func firstStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a *App) newUnpackCmd() *cobra.Command {
	var outDir string
	cmd := &cobra.Command{
		Use:   "unpack <archive>",
		Short: "Unpack a compressed bag archive into a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if outDir == "" {
				outDir = a.BagPath
			}
			th := a.theme()
			var pb *ui.ProgressBar
			err := archive.UnpackTarball(args[0], outDir, func(written, total int64) {
				if a.Format == "table" {
					if pb == nil {
						pb = th.NewProgressBar("Unpacking bag", total, true)
					}
					pb.Set(written, outDir)
				}
			})
			if pb != nil && err == nil {
				pb.Finish("unpacked")
			}
			if err != nil {
				return err
			}
			if a.Format == "json" || a.Format == "yaml" {
				return a.writeStructured(map[string]any{"output": outDir})
			}
			th.PrintSuccess("Unpacked %s into %s", args[0], outDir)
			return nil
		},
	}
	cmd.Flags().StringVarP(&outDir, "output", "o", "", "Destination directory (defaults to --bag)")
	return cmd
}
