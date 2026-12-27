// Package main provides the pdfrender CLI tool.
// pdfrender renders PDF pages to images.
package main

import (
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	domainrenderer "github.com/dh-kam/pdf-go/internal/domain/renderer"
	"github.com/dh-kam/pdf-go/internal/infrastructure/canvas"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/xref"
	"github.com/dh-kam/pdf-go/internal/infrastructure/renderer"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash"
	appversion "github.com/dh-kam/pdf-go/internal/version"
)

const pngFormat = "png"
const (
	pngCompressionBest = "best"
	pngCompressionFast = "fast"
	pngCompressionNone = "none"
)

// options represents CLI options.
type options struct {
	outputDir          string
	format             string
	prefix             string
	password           string
	dpi                float64
	scale              float64
	workers            int
	cacheSize          int
	cacheTTLSec        int
	maxPagePixels      int64
	maxInflightPix     int64
	quiet              bool
	enableCache        bool
	debugImageSampling bool
	imageSamplingMode  string
	failOnPageError    bool
	backend            string
	cpuProfile         string
	memProfile         string
	printMemStats      bool
	pngCompression     string
}

// renderStats represents rendering statistics.
type renderStats struct {
	outputFiles []string
	totalPages  int
	rendered    int
	failed      int
}

func main() {
	cmd, err := newRootCmd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newRootCmd() (*cobra.Command, error) {
	cfg := viper.New()
	cfg.SetEnvPrefix("PDFRENDER")
	cfg.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	cfg.AutomaticEnv()

	cmd := &cobra.Command{
		Use:           "pdfrender [flags] <pdf-file> [pdf-file ...]",
		Short:         "Render PDF pages to PNG images",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			showVersion, err := cmd.Flags().GetBool("version")
			if err != nil {
				return err
			}
			if showVersion {
				return nil
			}
			if len(args) == 0 {
				return fmt.Errorf("at least one PDF file is required")
			}
			return nil
		},
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			configFile := cfg.GetString("config")
			if configFile == "" {
				return nil
			}
			cfg.SetConfigFile(configFile)
			if err := cfg.ReadInConfig(); err != nil {
				return fmt.Errorf("read config file %q: %w", configFile, err)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if cfg.GetBool("version") {
				cmd.Printf("pdfrender version %s\n", appversion.Current)
				return nil
			}

			pages, err := parsePageSpec(cfg.GetString("pages"))
			if err != nil {
				return fmt.Errorf("parse --pages: %w", err)
			}

			format, err := normalizeImageFormat(cfg.GetString("format"))
			if err != nil {
				return fmt.Errorf("invalid --format: %w", err)
			}
			pngCompression, err := normalizePNGCompression(cfg.GetString("png-compression"))
			if err != nil {
				return fmt.Errorf("invalid --png-compression: %w", err)
			}
			imageSamplingMode, err := normalizeImageSamplingMode(cfg.GetString("image-sampling-mode"))
			if err != nil {
				return fmt.Errorf("invalid --image-sampling-mode: %w", err)
			}
			backend, err := normalizeBackend(cfg.GetString("backend"))
			if err != nil {
				return fmt.Errorf("invalid --backend: %w", err)
			}

			opts := options{
				outputDir:          cfg.GetString("output"),
				format:             format,
				prefix:             cfg.GetString("prefix"),
				password:           cfg.GetString("password"),
				dpi:                cfg.GetFloat64("dpi"),
				scale:              cfg.GetFloat64("scale"),
				workers:            cfg.GetInt("workers"),
				cacheSize:          cfg.GetInt("cache-size"),
				cacheTTLSec:        cfg.GetInt("cache-ttl-sec"),
				maxPagePixels:      cfg.GetInt64("max-page-pixels"),
				maxInflightPix:     cfg.GetInt64("max-inflight-pixels"),
				quiet:              cfg.GetBool("quiet"),
				enableCache:        cfg.GetBool("enable-cache"),
				debugImageSampling: cfg.GetBool("debug-image-sampling"),
				imageSamplingMode:  imageSamplingMode,
				failOnPageError:    cfg.GetBool("fail-on-page-error"),
				backend:            backend,
				cpuProfile:         cfg.GetString("cpuprofile"),
				memProfile:         cfg.GetString("memprofile"),
				printMemStats:      cfg.GetBool("print-mem-stats"),
				pngCompression:     pngCompression,
			}

			stopCPUProfile, writeMemProfile, err := startProfiling(opts)
			if err != nil {
				return err
			}
			defer stopCPUProfile()
			defer writeMemProfile()

			failed := 0
			for _, pdfFile := range args {
				if err := processPDF(pdfFile, pages, opts); err != nil {
					cmd.PrintErrf("Error processing %s: %v\n", pdfFile, err)
					failed++
				}
			}

			if failed > 0 {
				return fmt.Errorf("failed to process %d file(s)", failed)
			}
			return nil
		},
	}

	cmd.SetVersionTemplate("pdfrender version {{.Version}}\n")
	cmd.Version = appversion.Current

	flags := cmd.Flags()
	flags.BoolP("version", "v", false, "Show version information and exit")
	flags.String("config", "", "Path to configuration file")
	flags.StringP("output", "o", "", "Output directory (default: <filename>_rendered)")
	flags.StringP("pages", "p", "", "Render specific pages (e.g., 1, 1-5, 1,3,5)")
	flags.Float64P("dpi", "d", 72, "Render at specified DPI")
	flags.Float64P("scale", "s", 1.0, "Scale factor")
	flags.StringP("format", "f", pngFormat, "Output format (currently only png is supported)")
	flags.String("png-compression", pngCompressionBest, "PNG compression level: best | fast | none")
	flags.String("prefix", "", "Prefix for output files (default: input filename)")
	flags.IntP("workers", "w", 4, "Number of concurrent render workers")
	flags.Int("cache-size", 0, "Rendered-page cache size when --enable-cache is set (0: auto by workers)")
	flags.Int("cache-ttl-sec", 300, "Rendered-page cache TTL in seconds when --enable-cache is set")
	flags.Int64("max-page-pixels", 0, "Fail a page when estimated pixels exceed this limit (0: no limit)")
	flags.Int64("max-inflight-pixels", 0, "Auto-reduce workers so worst-case in-flight pixels stay under this limit (0: no limit)")
	flags.BoolP("quiet", "q", false, "Suppress progress output")
	flags.Bool("enable-cache", false, "Enable rendered-page cache during this command")
	flags.Bool("debug-image-sampling", false, "Print image sampling trace (doc/page/filter/CTM/sampler) to stderr")
	flags.String(
		"image-sampling-mode",
		domainrenderer.ImageSamplingModeLegacy,
		"Image sampling mode: legacy | adaptive-dct-iccbased-v1 | experimental-splash-scale-only-v1 | experimental-indexed-origin-downscale-phase-v1 (experimental)",
	)
	flags.String("password", "", "Password for encrypted PDF files")
	flags.Bool("fail-on-page-error", false, "Exit with an error when any page fails to render")
	flags.String("cpuprofile", "", "Write CPU profile to this file")
	flags.String("memprofile", "", "Write memory profile to this file")
	flags.String(
		"backend",
		canvas.BackendSplash,
		"Rendering backend: splash (default) or image-canvas.",
	)
	flags.Bool("print-mem-stats", false, "Print memory statistics (total allocations and current heap alloc) at the end of rendering")

	if err := cfg.BindPFlags(flags); err != nil {
		return nil, fmt.Errorf("bind flags: %w", err)
	}

	return cmd, nil
}

// processPDF processes a single PDF file and renders pages to images.
func processPDF(filePath string, pages []int, opts options) error {
	data, cleanupInput, err := readPDFInput(filePath)
	if err != nil {
		return fmt.Errorf("read file: %w", err)
	}
	defer cleanupInput()

	xrefTable := xref.NewTable(data)
	if err := xrefTable.Parse(); err != nil {
		return fmt.Errorf("parse PDF: %w", err)
	}

	if xrefTable.IsEncrypted() {
		if err := xrefTable.ParseEncryptionDict(opts.password); err != nil {
			return fmt.Errorf("parse encryption (try using --password): %w", err)
		}
		if !xrefTable.IsAuthenticated() {
			return fmt.Errorf("invalid password or unsupported encryption")
		}
	}

	doc := entity.NewDocument(xrefTable)
	catalog, err := xrefTable.GetCatalog()
	if err == nil {
		doc.SetCatalog(catalog)
	}

	pageCount, err := doc.PageCount()
	if err != nil {
		return fmt.Errorf("get page count: %w", err)
	}

	pagesToRender, err := resolvePagesToRender(pages, pageCount)
	if err != nil {
		return err
	}

	outputDir := resolveOutputDir(filePath, opts.outputDir)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}

	var pageEstimates map[int]pagePixelEstimate
	var maxEstimatedPixels int64
	if opts.maxPagePixels > 0 || opts.maxInflightPix > 0 {
		pageEstimates, maxEstimatedPixels, err = estimatePagePixelsForSelection(doc, pagesToRender, opts.dpi, opts.scale)
		if err != nil {
			return fmt.Errorf("estimate page pixels: %w", err)
		}
	}

	effectiveWorkers := resolveWorkerCount(opts.workers, opts.maxInflightPix, maxEstimatedPixels)
	effectiveCacheSize := resolveCacheSize(effectiveWorkers, opts.cacheSize)
	effectiveCacheTTL := resolveCacheTTLSeconds(opts.cacheTTLSec)
	if !opts.quiet && opts.maxInflightPix > 0 && effectiveWorkers != normalizeWorkers(opts.workers) {
		fmt.Printf("Adjusting workers %d -> %d due to --max-inflight-pixels=%d (max page pixels=%d)\n",
			normalizeWorkers(opts.workers),
			effectiveWorkers,
			opts.maxInflightPix,
			maxEstimatedPixels,
		)
	}
	if !opts.quiet && opts.enableCache {
		fmt.Printf("Cache config: size=%d, ttl=%s\n", effectiveCacheSize, effectiveCacheTTL)
	}

	rendererOptions := renderer.RendererOptions{
		MaxWorkers: effectiveWorkers,
		CacheSize:  effectiveCacheSize,
		CacheTTL:   effectiveCacheTTL,
		Backend:    opts.backend,
	}
	if rendererOptions.MaxWorkers <= 0 {
		rendererOptions.MaxWorkers = 4
	}

	r := renderer.NewConcurrentRenderer(rendererOptions)
	defer func() {
		_ = r.Close()
	}()

	ctx := context.Background()
	stats := renderStats{
		totalPages:  len(pagesToRender),
		outputFiles: make([]string, 0, len(pagesToRender)),
	}

	renderOpts := domainrenderer.RenderOptions{
		DPI:                opts.dpi,
		Scale:              opts.scale,
		EnableCache:        opts.enableCache,
		DebugImageSampling: opts.debugImageSampling,
		ImageSamplingMode:  opts.imageSamplingMode,
		BackgroundColor:    nil,
	}

	prefix := opts.prefix
	if prefix == "" {
		prefix = strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	}

	type pageJob struct {
		seq        int
		pageIndex  int
		page       *entity.Page
		outputPath string
		skipMsg    string
		prepErr    error
	}
	type pageResult struct {
		outputPath string
		renderErr  error
		saveErr    error
	}

	jobs := make([]pageJob, len(pagesToRender))
	runnable := make([]int, 0, len(pagesToRender))
	for i, pageIndex := range pagesToRender {
		job := pageJob{
			seq:        i,
			pageIndex:  pageIndex,
			outputPath: filepath.Join(outputDir, fmt.Sprintf("%s_page_%04d.%s", prefix, pageIndex+1, pngFormat)),
		}
		if opts.maxPagePixels > 0 {
			if estimate, ok := pageEstimates[pageIndex]; ok && estimate.pixels > opts.maxPagePixels {
				job.skipMsg = fmt.Sprintf(
					"Warning: Skipping page %d: estimated pixels %d (%dx%d) exceed limit %d\n",
					pageIndex+1,
					estimate.pixels,
					estimate.width,
					estimate.height,
					opts.maxPagePixels,
				)
				jobs[i] = job
				continue
			}
		}
		// Pre-resolve page objects on the coordinator goroutine so Document
		// page-tree lookups remain completely read-only inside parallel workers.
		page, err := doc.GetPage(pageIndex)
		if err != nil {
			job.prepErr = err
			jobs[i] = job
			continue
		}
		job.page = page
		jobs[i] = job
		runnable = append(runnable, i)
	}

	directCanvas := canUseDirectCanvasOutput(opts)
	workerCount := effectiveWorkers
	if workerCount < 1 {
		workerCount = 1
	}
	if workerCount > len(runnable) {
		workerCount = len(runnable)
	}

	results := make([]pageResult, len(jobs))
	renderOne := func(jobIdx int) {
		job := jobs[jobIdx]
		if directCanvas {
			c, err := r.RenderPageCanvas(ctx, job.page, renderOpts)
			if err != nil {
				results[jobIdx] = pageResult{renderErr: err}
				return
			}
			saveErr := saveCanvasWithCompression(c, job.outputPath, opts.format, opts.pngCompression)
			releaseCanvasIfSupported(c)
			results[jobIdx] = pageResult{outputPath: job.outputPath, saveErr: saveErr}
			return
		}
		img, err := r.RenderPage(ctx, job.page, renderOpts)
		if err != nil {
			results[jobIdx] = pageResult{renderErr: err}
			return
		}
		saveErr := saveImageWithCompression(img, job.outputPath, opts.format, opts.pngCompression)
		results[jobIdx] = pageResult{outputPath: job.outputPath, saveErr: saveErr}
	}

	if workerCount <= 1 {
		for _, jobIdx := range runnable {
			renderOne(jobIdx)
		}
	} else {
		var nextRun atomic.Int64
		var wg sync.WaitGroup
		for w := 0; w < workerCount; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					pos := int(nextRun.Add(1) - 1)
					if pos >= len(runnable) {
						return
					}
					renderOne(runnable[pos])
				}
			}()
		}
		wg.Wait()
	}

	for i, job := range jobs {
		if !opts.quiet {
			fmt.Printf("Rendering page %d/%d...\n", i+1, len(pagesToRender))
		}
		if job.skipMsg != "" {
			fmt.Fprint(os.Stderr, job.skipMsg)
			stats.failed++
			continue
		}
		if job.prepErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: Could not get page %d: %v\n", job.pageIndex+1, job.prepErr)
			stats.failed++
			continue
		}
		res := results[i]
		if res.renderErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: Could not render page %d: %v\n", job.pageIndex+1, res.renderErr)
			stats.failed++
			continue
		}
		if res.saveErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: Could not save page %d: %v\n", job.pageIndex+1, res.saveErr)
			stats.failed++
			continue
		}

		stats.rendered++
		stats.outputFiles = append(stats.outputFiles, res.outputPath)
		if !opts.quiet {
			fmt.Printf("  Saved: %s\n", res.outputPath)
		}
	}

	if !opts.quiet {
		fmt.Printf("\nRendering complete:\n")
		fmt.Printf("  Total pages: %d\n", stats.totalPages)
		fmt.Printf("  Rendered: %d\n", stats.rendered)
		if stats.failed > 0 {
			fmt.Printf("  Failed: %d\n", stats.failed)
		}
		fmt.Printf("  Output directory: %s\n", outputDir)
	}

	if stats.failed > 0 && stats.rendered == 0 {
		return fmt.Errorf("all pages failed to render")
	}
	if opts.failOnPageError && stats.failed > 0 {
		return fmt.Errorf("%d page(s) failed to render", stats.failed)
	}

	if opts.printMemStats {
		trimRendererMemoryPools()
		runtime.GC()
		var memStats runtime.MemStats
		runtime.ReadMemStats(&memStats)
		fmt.Printf("MemTotalAlloc: %d\n", memStats.TotalAlloc)
		fmt.Printf("MemAlloc: %d\n", memStats.Alloc)
	}

	return nil
}

func canUseDirectCanvasOutput(opts options) bool {
	return opts.backend == canvas.BackendSplash &&
		!opts.enableCache &&
		strings.EqualFold(opts.format, pngFormat)
}

func resolvePagesToRender(pages []int, pageCount int) ([]int, error) {
	if len(pages) == 0 {
		pagesToRender := make([]int, pageCount)
		for i := 0; i < pageCount; i++ {
			pagesToRender[i] = i
		}
		return pagesToRender, nil
	}

	pagesToRender := make([]int, 0, len(pages))
	for _, p := range pages {
		if p < 1 || p > pageCount {
			return nil, fmt.Errorf("page %d out of range (1-%d)", p, pageCount)
		}
		pagesToRender = append(pagesToRender, p-1)
	}
	return pagesToRender, nil
}

func resolveOutputDir(filePath string, outputDir string) string {
	if outputDir != "" {
		return outputDir
	}

	baseName := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	return baseName + "_rendered"
}

func normalizeImageFormat(format string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", pngFormat, "image/png":
		return pngFormat, nil
	default:
		return "", fmt.Errorf("unsupported format %q (only %s is supported)", format, pngFormat)
	}
}

func normalizePNGCompression(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", pngCompressionBest:
		return pngCompressionBest, nil
	case pngCompressionFast:
		return pngCompressionFast, nil
	case pngCompressionNone:
		return pngCompressionNone, nil
	default:
		return "", fmt.Errorf("unsupported PNG compression %q", value)
	}
}

func normalizeBackend(backend string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "", canvas.BackendSplash:
		return canvas.BackendSplash, nil
	case canvas.BackendImageCanvas:
		return canvas.BackendImageCanvas, nil
	default:
		return "", fmt.Errorf(
			"unsupported backend %q (valid: %s, %s)",
			backend,
			canvas.BackendImageCanvas,
			canvas.BackendSplash,
		)
	}
}

func normalizeImageSamplingMode(mode string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	switch normalized {
	case "", "default", domainrenderer.ImageSamplingModeLegacy:
		return domainrenderer.ImageSamplingModeLegacy, nil
	case domainrenderer.ImageSamplingModeAdaptiveDCTICCBasedV1:
		return domainrenderer.ImageSamplingModeAdaptiveDCTICCBasedV1, nil
	case domainrenderer.ImageSamplingModeExperimentalSplashScaleOnlyV1:
		return domainrenderer.ImageSamplingModeExperimentalSplashScaleOnlyV1, nil
	case domainrenderer.ImageSamplingModeExperimentalIndexedOriginDownscalePhaseV1:
		return domainrenderer.ImageSamplingModeExperimentalIndexedOriginDownscalePhaseV1, nil
	case domainrenderer.ImageSamplingModeExperimentalIndexedCMYKSimpleV1:
		return domainrenderer.ImageSamplingModeExperimentalIndexedCMYKSimpleV1, nil
	case domainrenderer.ImageSamplingModeExperimentalIndexedCMYKHybrid75V1:
		return domainrenderer.ImageSamplingModeExperimentalIndexedCMYKHybrid75V1, nil
	case domainrenderer.ImageSamplingModeExperimentalIndexedCMYKStdlibV1:
		return domainrenderer.ImageSamplingModeExperimentalIndexedCMYKStdlibV1, nil
	case domainrenderer.ImageSamplingModeExperimentalRGBTransparentEdgeUpscaleV1:
		return domainrenderer.ImageSamplingModeExperimentalRGBTransparentEdgeUpscaleV1, nil
	case domainrenderer.ImageSamplingModeExperimentalDCTGrayIgnoreICCV1:
		return domainrenderer.ImageSamplingModeExperimentalDCTGrayIgnoreICCV1, nil
	default:
		return "", fmt.Errorf(
			"unsupported mode %q (supported: %s, %s, %s, %s, %s, %s, %s, %s, %s)",
			mode,
			domainrenderer.ImageSamplingModeLegacy,
			domainrenderer.ImageSamplingModeAdaptiveDCTICCBasedV1,
			domainrenderer.ImageSamplingModeExperimentalSplashScaleOnlyV1,
			domainrenderer.ImageSamplingModeExperimentalIndexedOriginDownscalePhaseV1,
			domainrenderer.ImageSamplingModeExperimentalIndexedCMYKSimpleV1,
			domainrenderer.ImageSamplingModeExperimentalIndexedCMYKHybrid75V1,
			domainrenderer.ImageSamplingModeExperimentalIndexedCMYKStdlibV1,
			domainrenderer.ImageSamplingModeExperimentalRGBTransparentEdgeUpscaleV1,
			domainrenderer.ImageSamplingModeExperimentalDCTGrayIgnoreICCV1,
		)
	}
}

type pagePixelEstimate struct {
	width  int
	height int
	pixels int64
}

func estimatePagePixelsForSelection(
	doc *entity.Document,
	pageIndexes []int,
	dpi float64,
	scale float64,
) (map[int]pagePixelEstimate, int64, error) {
	out := make(map[int]pagePixelEstimate, len(pageIndexes))
	var maxPixels int64

	for _, pageIndex := range pageIndexes {
		page, err := doc.GetPage(pageIndex)
		if err != nil {
			return nil, 0, fmt.Errorf("get page %d: %w", pageIndex+1, err)
		}
		width, height, pixels, err := estimatePagePixels(page, dpi, scale)
		if err != nil {
			return nil, 0, fmt.Errorf("estimate page %d: %w", pageIndex+1, err)
		}
		out[pageIndex] = pagePixelEstimate{
			width:  width,
			height: height,
			pixels: pixels,
		}
		if pixels > maxPixels {
			maxPixels = pixels
		}
	}

	return out, maxPixels, nil
}

func estimatePagePixels(page *entity.Page, dpi float64, scale float64) (int, int, int64, error) {
	if page == nil {
		return 0, 0, 0, fmt.Errorf("nil page")
	}
	if math.IsNaN(dpi) || math.IsInf(dpi, 0) || dpi <= 0 {
		dpi = 72.0
	}
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		scale = 1.0
	}

	pageBox := page.CropBox()
	xMin := math.Min(pageBox[0], pageBox[2])
	xMax := math.Max(pageBox[0], pageBox[2])
	yMin := math.Min(pageBox[1], pageBox[3])
	yMax := math.Max(pageBox[1], pageBox[3])
	pageWidth := xMax - xMin
	pageHeight := yMax - yMin
	rotation := normalizePageRotation(page.Rotate())
	if rotation == 90 || rotation == 270 {
		pageWidth, pageHeight = pageHeight, pageWidth
	}

	width := pointsToPixels(pageWidth, dpi, scale)
	height := pointsToPixels(pageHeight, dpi, scale)
	if width <= 0 || height <= 0 {
		return 0, 0, 0, fmt.Errorf("invalid image size: %dx%d", width, height)
	}

	if int64(width) > math.MaxInt64/int64(height) {
		return 0, 0, 0, fmt.Errorf("pixel count overflow: %dx%d", width, height)
	}

	return width, height, int64(width) * int64(height), nil
}

func pointsToPixels(points, dpi, scale float64) int {
	if points < 0 {
		points = -points
	}
	pixels := points * (dpi / 72.0) * scale
	if math.IsNaN(pixels) || math.IsInf(pixels, 0) || pixels > float64(math.MaxInt32) {
		return 0
	}
	roundedUp := int(math.Ceil(pixels - 1e-9))
	if roundedUp < 1 {
		return 1
	}
	return roundedUp
}

func normalizePageRotation(rotation int) int {
	normalized := rotation % 360
	if normalized < 0 {
		normalized += 360
	}
	switch normalized {
	case 90, 180, 270:
		return normalized
	default:
		return 0
	}
}

func normalizeWorkers(workers int) int {
	if workers <= 0 {
		return 4
	}
	return workers
}

func resolveWorkerCount(workers int, maxInflightPixels, maxPagePixels int64) int {
	effectiveWorkers := normalizeWorkers(workers)
	if maxInflightPixels <= 0 || maxPagePixels <= 0 {
		return effectiveWorkers
	}

	budgetWorkers := int(maxInflightPixels / maxPagePixels)
	if budgetWorkers < 1 {
		budgetWorkers = 1
	}
	if budgetWorkers < effectiveWorkers {
		return budgetWorkers
	}
	return effectiveWorkers
}

func resolveCacheSize(workers, cacheSize int) int {
	if cacheSize > 0 {
		return cacheSize
	}

	// Auto-tuned defaults from profiling:
	// keep cache modest to avoid memory growth while preserving reuse.
	effectiveWorkers := normalizeWorkers(workers)
	autoSize := effectiveWorkers * 2
	if autoSize < 4 {
		autoSize = 4
	}
	if autoSize > 12 {
		autoSize = 12
	}
	return autoSize
}

func resolveCacheTTLSeconds(cacheTTLSec int) time.Duration {
	if cacheTTLSec <= 0 {
		return 300 * time.Second
	}
	return time.Duration(cacheTTLSec) * time.Second
}

// saveImage saves an image to a file.
func saveImage(img image.Image, path string, format string) (retErr error) {
	return saveImageWithCompression(img, path, format, pngCompressionBest)
}

func saveCanvasWithCompression(c interface{ Image() image.Image }, path string, format string, pngCompression string) (retErr error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()

	switch strings.ToLower(strings.TrimSpace(format)) {
	case pngFormat:
		level := zlib.BestCompression
		switch pngCompression {
		case pngCompressionFast:
			level = zlib.BestSpeed
		case pngCompressionNone:
			level = zlib.NoCompression
		}
		if src, ok := c.(rgb8ScanlineSource); ok {
			return encodePNGCanonicalRGB8WithCompression(file, src, level)
		}
		retErr = encodePNGCanonicalWithCompression(file, c.Image(), level)
	default:
		retErr = fmt.Errorf("unsupported image format: %s", format)
	}

	return retErr
}

func releaseCanvasIfSupported(c any) {
	if releaser, ok := c.(interface{ Release() }); ok {
		releaser.Release()
	}
}

func saveImageWithCompression(img image.Image, path string, format string, pngCompression string) (retErr error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()

	switch strings.ToLower(strings.TrimSpace(format)) {
	case pngFormat:
		level := zlib.BestCompression
		switch pngCompression {
		case pngCompressionFast:
			level = zlib.BestSpeed
		case pngCompressionNone:
			level = zlib.NoCompression
		}
		retErr = encodePNGCanonicalWithCompression(file, img, level)
	default:
		retErr = fmt.Errorf("unsupported image format: %s", format)
	}

	return retErr
}

// parsePageSpec parses a page specification string.
// Supports: single pages (1), ranges (1-5), and comma-separated lists (1,3,5).
func parsePageSpec(spec string) ([]int, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}

	parts := strings.Split(spec, ",")
	pages := make([]int, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		if strings.Contains(part, "-") {
			rangeParts := strings.Split(part, "-")
			if len(rangeParts) != 2 {
				return nil, fmt.Errorf("invalid page range: %s", part)
			}

			start, err := strconv.Atoi(strings.TrimSpace(rangeParts[0]))
			if err != nil {
				return nil, fmt.Errorf("invalid start page in range %s: %w", part, err)
			}

			end, err := strconv.Atoi(strings.TrimSpace(rangeParts[1]))
			if err != nil {
				return nil, fmt.Errorf("invalid end page in range %s: %w", part, err)
			}

			if start < 1 || end < 1 {
				return nil, fmt.Errorf("page numbers must be >= 1 in range %s", part)
			}

			if start > end {
				return nil, fmt.Errorf("start page must be <= end page in range %s", part)
			}
			const maxPageSpecEntries = 100000
			if end-start+1 > maxPageSpecEntries || len(pages)+(end-start+1) > maxPageSpecEntries {
				return nil, fmt.Errorf("page range %s exceeds safety limit (%d pages)", part, maxPageSpecEntries)
			}

			for i := start; i <= end; i++ {
				pages = append(pages, i)
			}
			continue
		}

		page, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("invalid page number: %s", part)
		}
		if page < 1 {
			return nil, fmt.Errorf("page numbers must be >= 1")
		}
		pages = append(pages, page)
	}

	return pages, nil
}

func startProfiling(opts options) (func(), func(), error) {
	stopCPUProfile := func() {}
	writeMemProfile := func() {}

	if opts.cpuProfile != "" {
		cpuFile, err := os.Create(opts.cpuProfile)
		if err != nil {
			return nil, nil, fmt.Errorf("create cpu profile: %w", err)
		}
		if err := pprof.StartCPUProfile(cpuFile); err != nil {
			_ = cpuFile.Close()
			return nil, nil, fmt.Errorf("start cpu profile: %w", err)
		}
		stopCPUProfile = func() {
			pprof.StopCPUProfile()
			_ = cpuFile.Close()
		}
	}

	if opts.memProfile != "" {
		memFile, err := os.Create(opts.memProfile)
		if err != nil {
			stopCPUProfile()
			return nil, nil, fmt.Errorf("create memory profile: %w", err)
		}
		writeMemProfile = func() {
			trimRendererMemoryPools()
			runtime.GC()
			_ = pprof.WriteHeapProfile(memFile)
			_ = memFile.Close()
		}
	}

	return stopCPUProfile, writeMemProfile, nil
}

func trimRendererMemoryPools() {
	splash.TrimMemoryPools()
}
