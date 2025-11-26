package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

func main() {
	targetFlag := flag.String("u", "", "Target Host URL")
	headerFlag := flag.String("H", "", "Custom Header (Format: Key:Value)")
	flag.Parse()

	if *targetFlag == "" {
		fmt.Println("Usage: -u <url> [-H <header>]")
		os.Exit(1)
	}

	targetURL := *targetFlag
	if !strings.HasPrefix(targetURL, "http") {
		targetURL = "https://" + targetURL
	}

	parsedURL, err := url.Parse(targetURL)
	if err != nil {
		log.Fatalf("Invalid URL: %v", err)
	}

	outputDir := filepath.Join("output", parsedURL.Hostname())
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		log.Fatalf("Directory error: %v", err)
	}
	fmt.Printf("Target: %s\nOutput Directory: %s\n", targetURL, outputDir)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.UserAgent("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"),
	)

	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()

	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	defer cancelCtx()

	var wg sync.WaitGroup
	var pendingRequests sync.Map

	chromedp.ListenTarget(ctx, func(ev interface{}) {
		switch event := ev.(type) {

		case *network.EventResponseReceived:
			if isJavaScript(event.Response.MimeType, event.Response.URL) {
				pendingRequests.Store(event.RequestID, event.Response.URL)
			}

		case *network.EventLoadingFinished:
			if urlVal, ok := pendingRequests.Load(event.RequestID); ok {
				reqURL := urlVal.(string)
				reqID := event.RequestID

				pendingRequests.Delete(reqID)

				wg.Add(1)
				go func(id network.RequestID, u string) {
					defer wg.Done()

					dlCtx, cancelDl := context.WithTimeout(ctx, 10*time.Second)
					defer cancelDl()

					var body []byte
					err := chromedp.Run(dlCtx, chromedp.ActionFunc(func(c context.Context) error {
						var err error
						body, err = network.GetResponseBody(id).Do(c)
						return err
					}))

					if err != nil {
						if !strings.Contains(err.Error(), "No resource") {
							log.Printf("Failed to download %s: %v", u, err)
						}
						return
					}

					saveFileDirect(u, body, outputDir)
				}(reqID, reqURL)
			}
		}
	})

	actions := []chromedp.Action{
		network.Enable(),
		network.SetCacheDisabled(true),
	}

	if *headerFlag != "" {
		parts := strings.SplitN(*headerFlag, ":", 2)
		if len(parts) == 2 {
			headers := map[string]interface{}{
				strings.TrimSpace(parts[0]): strings.TrimSpace(parts[1]),
			}
			actions = append(actions, network.SetExtraHTTPHeaders(network.Headers(headers)))
		}
	}

	actions = append(actions,
		chromedp.Navigate(targetURL),
		// Wait for network to be idle or a fixed sleep to allow scripts to load
		chromedp.Sleep(10*time.Second),
	)

	fmt.Println("Navigating and scanning...")
	if err := chromedp.Run(ctx, actions...); err != nil {
		log.Printf("Browser Error: %v", err)
	}

	fmt.Println("Navigation complete. Waiting for pending downloads to finish...")
	wg.Wait()
	fmt.Println("Done.")
}

func saveFileDirect(urlStr string, body []byte, outDir string) {
	fileName := path.Base(urlStr)
	if idx := strings.Index(fileName, "?"); idx != -1 {
		fileName = fileName[:idx]
	}
	if fileName == "" || fileName == "/" || fileName == "." || len(fileName) > 100 {
		fileName = "script.js"
	}
	if !strings.HasSuffix(fileName, ".js") {
		fileName += ".js"
	}

	hash := md5.Sum([]byte(urlStr))
	prefix := hex.EncodeToString(hash[:])[:6]
	fullPath := filepath.Join(outDir, fmt.Sprintf("%s_%s", prefix, fileName))

	if err := os.WriteFile(fullPath, body, 0644); err != nil {
		fmt.Printf("Write error for %s: %v\n", fileName, err)
		return
	}

	fmt.Printf("[Saved] %s -> %s\n", urlStr, filepath.Base(fullPath))
}

func isJavaScript(mime string, u string) bool {
	mime = strings.ToLower(mime)
	if strings.Contains(mime, "javascript") || strings.Contains(mime, "ecmascript") {
		return true
	}
	ext := strings.ToLower(path.Ext(u))
	if idx := strings.Index(ext, "?"); idx != -1 {
		ext = ext[:idx]
	}

	if ext == ".js" || ext == ".mjs" || ext == ".cjs" {
		return true
	}
	return false
}