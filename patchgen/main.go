package main

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type record struct {
	port, variable, url, filename, sha512 string
	start, count                          int
}

type edit struct {
	start, count int
	variable     string
	filename     string
}

type downloadJob struct {
	port, url, sha512, destination string
}

var (
	nameRE         = regexp.MustCompile(`^[A-Za-z0-9_.+-]+$`)
	variableRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	placeholderRE  = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
	downloadCallRE = regexp.MustCompile(`^[\t ]*vcpkg_download_distfile[\t ]*\(`)
	downloadEndRE  = regexp.MustCompile(`^[\t ]*\)[\t ]*(#.*)?$`)
	selectedFileRE = regexp.MustCompile(`(?i)\.(patch|diff|txt)(\?|$)`)
	urlSchemeRE    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	httpClient     = newHTTPClient()
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("expected command: downloads or routes")
	}
	switch args[0] {
	case "downloads":
		return runDownloads(args[1:])
	case "routes":
		return runRoutes(args[1:])
	default:
		return fmt.Errorf("unknown command %q; expected downloads or routes", args[0])
	}
}

func runDownloads(args []string) error {
	flags := flag.NewFlagSet("downloads", flag.ContinueOnError)
	upstream := flags.String("upstream", "", "clean pinned vcpkg checkout")
	output := flags.String("output", "", "combined patch file to create or replace")
	jobs := flags.Int("jobs", 8, "maximum concurrent downloads")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *upstream == "" || *output == "" || *jobs < 1 {
		return errors.New("downloads: -upstream and -output are required; -jobs must be positive")
	}

	upstreamRoot, outputPath, err := validatePaths(*upstream, *output)
	if err != nil {
		return err
	}
	workRoot, err := os.MkdirTemp("", "vcpkg-patchgen-downloads-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workRoot)

	records, portfileCount, err := scanPortfiles(upstreamRoot)
	if err != nil {
		return err
	}
	fmt.Printf("scanned %d portfiles and selected %d download calls\n", portfileCount, len(records))
	git, err := exec.LookPath("git")
	if err != nil {
		return errors.New("git is required")
	}
	if err := os.MkdirAll(filepath.Join(workRoot, "a", "ports"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(workRoot, "b", "ports"), 0o755); err != nil {
		return err
	}

	edits := make(map[string][]edit)
	destinations := make(map[string]bool)
	var downloads []downloadJob
	for _, rec := range records {
		portDir := filepath.Join(upstreamRoot, "ports", rec.port)
		portfile := filepath.Join(portDir, "portfile.cmake")
		if _, err := os.Stat(portfile); err != nil {
			return fmt.Errorf("%s: %w", rec.port, err)
		}
		filename, err := resolveVariables(portDir, rec.filename)
		if err != nil {
			return fmt.Errorf("%s filename: %w", rec.port, err)
		}
		if !nameRE.MatchString(filename) {
			return fmt.Errorf("%s: resolved filename is not a plain basename: %q", rec.port, filename)
		}
		if _, err := os.Stat(filepath.Join(portDir, filename)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s/%s already exists upstream", rec.port, filename)
		}

		oldPort := filepath.Join(workRoot, "a", "ports", rec.port, "portfile.cmake")
		newPort := filepath.Join(workRoot, "b", "ports", rec.port, "portfile.cmake")
		if _, ok := edits[rec.port]; !ok {
			if err := copyFile(portfile, oldPort); err != nil {
				return err
			}
			if err := copyFile(portfile, newPort); err != nil {
				return err
			}
		}
		destination := filepath.Join(workRoot, "b", "ports", rec.port, filename)
		if destinations[destination] {
			return fmt.Errorf("duplicate bundled destination: %s/%s", rec.port, filename)
		}
		destinations[destination] = true
		downloads = append(downloads, downloadJob{rec.port, rec.url, rec.sha512, destination})
		edits[rec.port] = append(edits[rec.port], edit{rec.start, rec.count, rec.variable, filename})
	}
	if err := downloadAll(downloads, *jobs, download); err != nil {
		return err
	}
	artifacts := len(records)
	fmt.Printf("downloaded and SHA512-verified %d files using up to %d workers\n", artifacts, *jobs)

	for port, portEdits := range edits {
		path := filepath.Join(workRoot, "b", "ports", port, "portfile.cmake")
		contents, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		contents, err = replaceCalls(contents, portEdits)
		if err != nil {
			return fmt.Errorf("%s: %w", port, err)
		}
		if err := os.WriteFile(path, contents, 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("replaced %d download calls\n", artifacts)

	rawPatch := filepath.Join(workRoot, "raw.patch")
	if err := gitDiff(git, workRoot, rawPatch, 0, true); err != nil {
		return err
	}
	raw, err := os.ReadFile(rawPatch)
	if err != nil {
		return err
	}
	if err := os.WriteFile(outputPath, minimalPatch(raw), 0o644); err != nil {
		return err
	}
	fmt.Printf("created %s\n\n", outputPath)
	fmt.Printf("Check:\n  git -C %q apply --unidiff-zero --check %q\n", upstreamRoot, outputPath)
	fmt.Printf("Apply:\n  git -C %q apply --unidiff-zero %q\n", upstreamRoot, outputPath)
	return nil
}

func runRoutes(args []string) error {
	flags := flag.NewFlagSet("routes", flag.ContinueOnError)
	upstream := flags.String("upstream", "", "clean pinned vcpkg checkout")
	routes := flags.String("routes", "", "space-delimited route mapping file")
	output := flags.String("output", "", "combined patch file to create or replace")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *upstream == "" || *routes == "" || *output == "" {
		return errors.New("routes: -upstream, -routes, and -output are required")
	}

	upstreamRoot, outputPath, err := validatePaths(*upstream, *output)
	if err != nil {
		return err
	}
	routesPath, err := filepath.Abs(*routes)
	if err != nil {
		return err
	}
	origins, err := readRouteOrigins(routesPath)
	if err != nil {
		return err
	}
	entries, portfileCount, urlListCount, err := scanPromotions(upstreamRoot, origins)
	if err != nil {
		return err
	}
	fmt.Printf("scanned %d portfiles and %d URLS lists; selected %d ports\n", portfileCount, urlListCount, len(entries))
	if len(entries) == 0 {
		if err := os.WriteFile(outputPath, nil, 0o644); err != nil {
			return err
		}
		fmt.Printf("created empty %s; no URL promotions are required\n", outputPath)
		return nil
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return errors.New("git is required")
	}
	workRoot, err := os.MkdirTemp("", "vcpkg-patchgen-routes-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workRoot)

	for _, entry := range entries {
		portfile := filepath.Join(upstreamRoot, "ports", entry.port, "portfile.cmake")
		contents, err := os.ReadFile(portfile)
		if err != nil {
			return fmt.Errorf("%s: %w", entry.port, err)
		}
		promoted, err := promoteURL(contents, entry.url)
		if err != nil {
			return fmt.Errorf("%s: %w", entry.port, err)
		}
		oldPort := filepath.Join(workRoot, "a", "ports", entry.port, "portfile.cmake")
		newPort := filepath.Join(workRoot, "b", "ports", entry.port, "portfile.cmake")
		if err := copyFile(portfile, oldPort); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(newPort), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(newPort, promoted, 0o644); err != nil {
			return err
		}
	}

	rawPatch := filepath.Join(workRoot, "raw.patch")
	if err := gitDiff(git, workRoot, rawPatch, 0, false); err != nil {
		return err
	}
	raw, err := os.ReadFile(rawPatch)
	if err != nil {
		return err
	}
	if err := os.WriteFile(outputPath, minimalPatch(raw), 0o644); err != nil {
		return err
	}
	fmt.Printf("created %s with URL promotions for %d ports\n\n", outputPath, len(entries))
	fmt.Printf("Check:\n  git -C %q apply --unidiff-zero --check %q\n", upstreamRoot, outputPath)
	fmt.Printf("Apply:\n  git -C %q apply --unidiff-zero %q\n", upstreamRoot, outputPath)
	return nil
}

func validatePaths(upstream, output string) (string, string, error) {
	upstreamRoot, err := filepath.Abs(upstream)
	if err != nil {
		return "", "", err
	}
	outputPath, err := filepath.Abs(output)
	if err != nil {
		return "", "", err
	}
	if info, err := os.Stat(filepath.Join(upstreamRoot, "ports")); err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("upstream ports directory not found: %s", filepath.Join(upstreamRoot, "ports"))
	}
	if info, err := os.Stat(filepath.Dir(outputPath)); err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("output directory does not exist: %s", filepath.Dir(outputPath))
	}
	return upstreamRoot, outputPath, nil
}

type promotionEntry struct {
	port, url string
}

func readRouteOrigins(path string) ([]string, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var origins []string
	for index, rawLine := range strings.Split(string(contents), "\n") {
		if strings.TrimSpace(rawLine) == "" {
			continue
		}
		fields := strings.Split(rawLine, " ")
		if len(fields) != 2 || fields[0] == "" || fields[1] == "" {
			return nil, fmt.Errorf("%s:%d: expected '<origin> <proxy-path>'", path, index+1)
		}
		origins = append(origins, fields[0])
	}
	if len(origins) == 0 {
		return nil, fmt.Errorf("%s: no routes found", path)
	}
	return origins, nil
}

func scanPromotions(upstream string, origins []string) ([]promotionEntry, int, int, error) {
	paths, err := filepath.Glob(filepath.Join(upstream, "ports", "*", "portfile.cmake"))
	if err != nil || len(paths) == 0 {
		return nil, 0, 0, errors.New("no upstream portfiles found")
	}
	sort.Strings(paths)
	var entries []promotionEntry
	urlListCount := 0
	for _, path := range paths {
		port := filepath.Base(filepath.Dir(path))
		matchedURL, lists, err := scanPromotionPortfile(path, origins)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("%s: %w", port, err)
		}
		urlListCount += lists
		if matchedURL != "" {
			entries = append(entries, promotionEntry{port, matchedURL})
		}
	}
	return entries, len(paths), urlListCount, nil
}

func scanPromotionPortfile(path string, origins []string) (string, int, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	lines := bytes.SplitAfter(contents, []byte{'\n'})
	var call [][]byte
	start := 0
	matchedURL := ""
	urlListCount := 0
	for index, rawLine := range lines {
		line := bytes.TrimSuffix(bytes.TrimSuffix(rawLine, []byte{'\n'}), []byte{'\r'})
		if call == nil {
			if !downloadCallRE.Match(line) {
				continue
			}
			start = index + 1
		}
		call = append(call, line)
		if !downloadEndRE.Match(line) {
			continue
		}
		match, lists, err := promotionFromCall(bytes.Join(call, []byte{'\n'}), origins)
		if err != nil {
			return "", 0, fmt.Errorf("line %d: %w", start, err)
		}
		urlListCount += lists
		if matchedURL == "" {
			matchedURL = match
		}
		call = nil
	}
	if call != nil {
		return "", 0, fmt.Errorf("line %d: unterminated vcpkg_download_distfile()", start)
	}
	return matchedURL, urlListCount, nil
}

func promotionFromCall(call []byte, origins []string) (string, int, error) {
	opening, closing := bytes.IndexByte(call, '('), bytes.LastIndexByte(call, ')')
	if opening < 0 || closing <= opening {
		return "", 0, errors.New("malformed vcpkg_download_distfile()")
	}
	words, err := cmakeWords(call[opening+1 : closing])
	if err != nil {
		return "", 0, err
	}
	endKeywords := map[string]bool{
		"ALWAYS_REDOWNLOAD": true,
		"FILENAME":          true,
		"SHA512":            true,
		"SKIP_SHA512":       true,
	}
	matchedURL := ""
	urlListCount := 0
	for index := 0; index < len(words); index++ {
		if words[index] != "URLS" {
			continue
		}
		index++
		var values []string
		for index < len(words) && !endKeywords[words[index]] {
			values = append(values, words[index])
			index++
		}
		index--
		urlListCount++
		routedURL, err := firstRoutedURLToPromote(values, origins)
		if err != nil {
			return "", 0, err
		}
		if matchedURL == "" {
			matchedURL = routedURL
		}
	}
	return matchedURL, urlListCount, nil
}

// firstRoutedURLToPromote returns the first routed URL after a known, unrouted
// primary URL. An empty result means that the URL list needs no promotion.
func firstRoutedURLToPromote(values, origins []string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	statuses := make([]int, len(values))
	for index, value := range values {
		if !urlSchemeRE.MatchString(value) {
			statuses[index] = -1
			continue
		}
		for _, origin := range origins {
			if strings.HasPrefix(value, origin) {
				statuses[index] = 1
				break
			}
		}
	}
	if statuses[0] == 1 {
		return "", nil
	}
	if statuses[0] == 0 {
		for index := 1; index < len(statuses); index++ {
			if statuses[index] == 1 {
				return values[index], nil
			}
		}
	}
	if len(values) == 1 && statuses[0] == -1 {
		return "", nil
	}
	var unresolved []string
	for index, status := range statuses {
		if status == -1 {
			unresolved = append(unresolved, values[index])
		}
	}
	if len(unresolved) != 0 {
		return "", fmt.Errorf("unresolved URLS values could affect classification: %s", strings.Join(unresolved, ", "))
	}
	return "", nil
}

func promoteURL(contents []byte, matchedURL string) ([]byte, error) {
	lines := bytes.SplitAfter(contents, []byte{'\n'})
	target := -1
	matches := 0
	lastURLs := -1
	urlsLineRE := regexp.MustCompile(`^[\t ]*URLS(?:[\t ]|$)`)
	for index, rawLine := range lines {
		line := bytes.TrimSuffix(bytes.TrimSuffix(rawLine, []byte{'\n'}), []byte{'\r'})
		if urlsLineRE.Match(line) {
			lastURLs = index
		}
		if bytes.Contains(line, []byte(matchedURL)) {
			matches++
			target = lastURLs
		}
	}
	if matches != 1 || target < 0 {
		return nil, errors.New("expected matched URL exactly once after a URLS line")
	}

	line := bytes.TrimSuffix(bytes.TrimSuffix(lines[target], []byte{'\n'}), []byte{'\r'})
	indentLength := len(line) - len(bytes.TrimLeft(line, " \t"))
	replacement := append([]byte(nil), line[:indentLength]...)
	replacement = append(replacement, `URLS "`...)
	replacement = append(replacement, matchedURL...)
	replacement = append(replacement, '"')
	if bytes.HasSuffix(lines[target], []byte("\r\n")) {
		replacement = append(replacement, '\r', '\n')
	} else if bytes.HasSuffix(lines[target], []byte{'\n'}) {
		replacement = append(replacement, '\n')
	}
	lines[target] = replacement
	return bytes.Join(lines, nil), nil
}

func scanPortfiles(upstream string) ([]record, int, error) {
	paths, err := filepath.Glob(filepath.Join(upstream, "ports", "*", "portfile.cmake"))
	if err != nil || len(paths) == 0 {
		return nil, 0, errors.New("no upstream portfiles found")
	}
	sort.Strings(paths)
	var records []record
	for _, path := range paths {
		port := filepath.Base(filepath.Dir(path))
		found, err := scanPortfile(port, path)
		if err != nil {
			return nil, 0, fmt.Errorf("%s: %w", port, err)
		}
		records = append(records, found...)
	}
	return records, len(paths), nil
}

func scanPortfile(port, path string) ([]record, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := bytes.SplitAfter(contents, []byte{'\n'})
	var records []record
	var call [][]byte
	start := 0
	for index, rawLine := range lines {
		line := bytes.TrimSuffix(bytes.TrimSuffix(rawLine, []byte{'\n'}), []byte{'\r'})
		if call == nil {
			if !downloadCallRE.Match(line) {
				continue
			}
			start = index + 1
		}
		call = append(call, line)
		if !downloadEndRE.Match(line) {
			continue
		}
		rec, selected, err := parseDownloadCall(port, filepath.Dir(path), call, start)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", start, err)
		}
		if selected {
			records = append(records, rec)
		}
		call = nil
	}
	if call != nil {
		return nil, fmt.Errorf("line %d: unterminated vcpkg_download_distfile()", start)
	}
	return records, nil
}

func parseDownloadCall(port, portDir string, lines [][]byte, start int) (record, bool, error) {
	call := bytes.Join(lines, []byte{'\n'})
	opening, closing := bytes.IndexByte(call, '('), bytes.LastIndexByte(call, ')')
	if opening < 0 || closing <= opening {
		return record{}, false, errors.New("malformed vcpkg_download_distfile()")
	}
	words, err := cmakeWords(call[opening+1 : closing])
	if err != nil {
		return record{}, false, err
	}
	if len(words) == 0 || !variableRE.MatchString(words[0]) {
		return record{}, false, errors.New("missing or invalid output variable")
	}

	known := map[string]bool{
		"URLS": true, "FILENAME": true, "SHA512": true,
		"SILENT_EXIT": true, "SKIP_SHA512": true, "ALWAYS_REDOWNLOAD": true,
	}
	var filename, checksum string
	var urls []string
	for index := 1; index < len(words); {
		switch words[index] {
		case "FILENAME", "SHA512":
			key := words[index]
			index++
			if index >= len(words) || known[words[index]] {
				return record{}, false, fmt.Errorf("%s has no value", key)
			}
			if key == "FILENAME" {
				filename = words[index]
			} else {
				checksum = words[index]
			}
			index++
		case "URLS":
			index++
			for index < len(words) && !known[words[index]] {
				urls = append(urls, strings.Split(words[index], ";")...)
				index++
			}
		default:
			index++
		}
	}

	selected := strings.Contains(strings.ToLower(words[0]), "patch") || strings.Contains(strings.ToLower(words[0]), "diff")
	for _, candidate := range append([]string{filename}, urls...) {
		selected = selected || selectedFileRE.MatchString(candidate)
	}
	if !selected {
		return record{}, false, nil
	}
	if len(urls) == 0 || filename == "" || checksum == "" {
		return record{}, false, errors.New("selected download must specify URLS, FILENAME, and SHA512")
	}
	url, err := resolveVariables(portDir, urls[0]) // Deliberately no fallback URL.
	if err != nil {
		return record{}, false, fmt.Errorf("URL: %w", err)
	}
	return record{port, words[0], url, filename, checksum, start, len(lines)}, true, nil
}

func cmakeWords(input []byte) ([]string, error) {
	var words []string
	for index := 0; index < len(input); {
		for index < len(input) && (input[index] == ' ' || input[index] == '\t' || input[index] == '\r' || input[index] == '\n') {
			index++
		}
		if index == len(input) {
			break
		}
		if input[index] == '#' {
			for index < len(input) && input[index] != '\n' {
				index++
			}
			continue
		}
		if input[index] == '"' {
			index++
			var word strings.Builder
			for index < len(input) && input[index] != '"' {
				if input[index] == '\\' && index+1 < len(input) {
					index++
				}
				word.WriteByte(input[index])
				index++
			}
			if index == len(input) {
				return nil, errors.New("unterminated quoted argument")
			}
			words = append(words, word.String())
			index++
			continue
		}
		if input[index] == '[' {
			equals := 0
			for index+1+equals < len(input) && input[index+1+equals] == '=' {
				equals++
			}
			if index+1+equals < len(input) && input[index+1+equals] == '[' {
				begin := index + equals + 2
				closing := []byte("]" + strings.Repeat("=", equals) + "]")
				end := bytes.Index(input[begin:], closing)
				if end < 0 {
					return nil, errors.New("unterminated bracket argument")
				}
				words = append(words, string(input[begin:begin+end]))
				index = begin + end + len(closing)
				continue
			}
		}
		begin := index
		for index < len(input) && !bytes.ContainsRune([]byte(" \t\r\n#"), rune(input[index])) {
			index++
		}
		words = append(words, string(input[begin:index]))
	}
	return words, nil
}

func resolveVariables(portDir, value string) (string, error) {
	portfile, err := os.ReadFile(filepath.Join(portDir, "portfile.cmake"))
	if err != nil {
		return "", err
	}
	for {
		match := placeholderRE.FindStringSubmatch(value)
		if match == nil {
			return value, nil
		}
		name := match[1]
		var replacement string
		if name == "VERSION" {
			manifest, err := os.ReadFile(filepath.Join(portDir, "vcpkg.json"))
			if err != nil {
				return "", err
			}
			var values map[string]any
			if err := json.Unmarshal(manifest, &values); err != nil {
				return "", err
			}
			for _, key := range []string{"version", "version-semver", "version-date", "version-string"} {
				if candidate, ok := values[key].(string); ok {
					replacement = candidate
					break
				}
			}
		} else {
			pattern := regexp.MustCompile(`(?m)^[\t ]*set[\t ]*\([\t ]*` + regexp.QuoteMeta(name) + `[\t ]+"?([^"\t )]+)"?[\t ]*\)`)
			if found := pattern.FindSubmatch(portfile); found != nil {
				replacement = string(found[1])
			}
		}
		if replacement == "" {
			return "", fmt.Errorf("cannot resolve ${%s}", name)
		}
		value = strings.ReplaceAll(value, match[0], replacement)
	}
}

func copyFile(source, destination string) error {
	contents, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	return os.WriteFile(destination, contents, 0o644)
}

func downloadAll(downloads []downloadJob, workers int, fetch func(context.Context, string, string, string) error) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queue := make(chan downloadJob)
	var group sync.WaitGroup
	var once sync.Once
	var firstErr error
	if workers > len(downloads) {
		workers = len(downloads)
	}
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for job := range queue {
				err := fetch(ctx, job.url, job.sha512, job.destination)
				if err != nil {
					once.Do(func() {
						firstErr = fmt.Errorf("%s: %w", job.port, err)
						cancel()
					})
					return
				}
			}
		}()
	}
send:
	for _, job := range downloads {
		select {
		case queue <- job:
		case <-ctx.Done():
			break send
		}
	}
	close(queue)
	group.Wait()
	return firstErr
}

func download(ctx context.Context, url, expectedHex, destination string) error {
	expected, err := hex.DecodeString(expectedHex)
	if err != nil || len(expected) != sha512.Size {
		return errors.New("invalid SHA512")
	}
	var response *http.Response
	for attempt := 1; attempt <= 3; attempt++ {
		request, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if requestErr != nil {
			return requestErr
		}
		// Some upstreams allow libcurl clients but challenge generic automation agents.
		request.Header.Set("User-Agent", "curl/8.7.1")
		response, err = httpClient.Do(request)
		if err == nil && response.StatusCode != http.StatusTooManyRequests && response.StatusCode < 500 {
			break
		}
		if response != nil {
			response.Body.Close()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt < 3 {
			time.Sleep(time.Duration(attempt) * time.Second)
		}
	}
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("GET %s: %s", url, response.Status)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	temporary := destination + ".part"
	f, err := os.Create(temporary)
	if err != nil {
		return err
	}
	hash := sha512.New()
	_, copyErr := io.Copy(io.MultiWriter(f, hash), response.Body)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || !bytes.Equal(hash.Sum(nil), expected) {
		os.Remove(temporary)
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		return errors.New("SHA512 mismatch")
	}
	return os.Rename(temporary, destination)
}

func newHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxConnsPerHost = 2
	transport.MaxIdleConnsPerHost = 2
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, _ string, address string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp4", address)
	}
	return &http.Client{Transport: transport}
}

func replaceCalls(contents []byte, edits []edit) ([]byte, error) {
	lines := bytes.SplitAfter(contents, []byte{'\n'})
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var result bytes.Buffer
	next := 0
	for _, change := range edits {
		first := change.start - 1
		last := first + change.count
		if first < next || first < 0 || last > len(lines) {
			return nil, fmt.Errorf("invalid or overlapping span %d+%d", change.start, change.count)
		}
		opening := bytes.TrimSuffix(bytes.TrimSuffix(lines[first], []byte{'\n'}), []byte{'\r'})
		trimmed := bytes.TrimLeft(opening, " \t")
		if !bytes.HasPrefix(trimmed, []byte("vcpkg_download_distfile")) {
			return nil, fmt.Errorf("line %d does not start vcpkg_download_distfile", change.start)
		}
		result.Write(bytes.Join(lines[next:first], nil))
		result.Write(opening[:len(opening)-len(trimmed)])
		fmt.Fprintf(&result, "set(%s \"${CMAKE_CURRENT_LIST_DIR}/%s\")", change.variable, change.filename)
		if bytes.HasSuffix(lines[last-1], []byte("\r\n")) {
			result.WriteString("\r\n")
		} else if bytes.HasSuffix(lines[last-1], []byte{'\n'}) {
			result.WriteByte('\n')
		}
		next = last
	}
	result.Write(bytes.Join(lines[next:], nil))
	return result.Bytes(), nil
}

func gitDiff(git, workRoot, output string, contextLines int, binary bool) error {
	f, err := os.Create(output)
	if err != nil {
		return err
	}
	defer f.Close()
	var stderr bytes.Buffer
	// Git for Windows commonly enables core.autocrlf globally. These patches
	// must describe the upstream files byte-for-byte, including ports that are
	// intentionally stored with CRLF line endings.
	args := []string{"-c", "core.autocrlf=false", "diff", "--no-index", "--no-prefix"}
	if binary {
		args = append(args, "--binary")
	}
	args = append(args, fmt.Sprintf("--unified=%d", contextLines), "--", "a", "b")
	cmd := exec.Command(git, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = workRoot, f, &stderr
	err = cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		return fmt.Errorf("git diff --no-index: %w: %s", err, stderr.String())
	}
	return nil
}

func minimalPatch(raw []byte) []byte {
	var result bytes.Buffer
	var section [][]byte
	flush := func() {
		if len(section) == 0 {
			return
		}
		joined := bytes.Join(section, nil)
		if bytes.Contains(joined, []byte("GIT binary patch\n")) {
			result.Write(joined)
			return
		}
		started := false
		for _, line := range section {
			if !started {
				started = bytes.HasPrefix(line, []byte("--- "))
				if !started {
					continue
				}
			}
			if bytes.HasPrefix(line, []byte("@@ ")) {
				if closing := bytes.Index(line[3:], []byte(" @@")); closing >= 0 {
					end := 3 + closing + 3
					line = append(append([]byte(nil), line[:end]...), '\n')
				}
			}
			result.Write(line)
		}
	}
	for _, line := range bytes.SplitAfter(raw, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("diff --git ")) {
			flush()
			section = section[:0]
		}
		section = append(section, line)
	}
	flush()
	return result.Bytes()
}
