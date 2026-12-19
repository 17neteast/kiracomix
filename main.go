package main

import (
	"archive/zip"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

type Comic struct {
	Archive *zip.ReadCloser
	Pages   []*zip.File
}

func isImage(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return true
	}
	return false
}

func openCBZ(path string) (*Comic, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}

	var pages []*zip.File
	for _, f := range r.File {
		// Skip directories and macOS resource fork files
		if f.FileInfo().IsDir() || strings.HasPrefix(filepath.Base(f.Name), ".") {
			continue
		}
		if isImage(f.Name) {
			pages = append(pages, f)
		}
	}

	if len(pages) == 0 {
		r.Close()
		return nil, fmt.Errorf("no valid images found in %s", path)
	}

	sort.Slice(pages, func(i, j int) bool {
		return pages[i].Name < pages[j].Name
	})

	return &Comic{Archive: r, Pages: pages}, nil
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	}
	if cmd != nil {
		_ = cmd.Start()
	}
}

const viewerHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<title>kiracomix</title>
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  body {
    background-color: #0b0b0d;
    color: #e4e4e7;
    font-family: system-ui, -apple-system, sans-serif;
    display: flex;
    flex-direction: column;
    height: 100vh;
    overflow: hidden;
  }
  header {
    background: #141418;
    border-bottom: 1px solid #27272a;
    padding: 10px 20px;
    display: flex;
    justify-content: space-between;
    align-items: center;
    user-select: none;
  }
  .controls { display: flex; gap: 10px; align-items: center; }
  button {
    background: #27272a;
    color: #f4f4f5;
    border: 1px solid #3f3f46;
    padding: 6px 14px;
    border-radius: 4px;
    cursor: pointer;
    font-size: 14px;
  }
  button:hover { background: #3f3f46; }
  button:disabled { opacity: 0.4; cursor: not-allowed; }
  #viewer {
    flex: 1;
    display: flex;
    justify-content: center;
    align-items: center;
    overflow: auto;
    padding: 16px;
  }
  #page-img {
    max-height: 100%;
    max-width: 100%;
    object-fit: contain;
    box-shadow: 0 10px 30px rgba(0,0,0,0.8);
    transition: transform 0.1s ease;
  }
  .fit-width #page-img {
    max-height: none;
    width: 85%;
  }
</style>
</head>
<body>
<header>
  <div><strong>kiracomix</strong> &mdash; <span id="title"></span></div>
  <div class="controls">
    <button id="prev-btn" onclick="prevPage()">&larr; Prev</button>
    <span id="counter">1 / 1</span>
    <button id="next-btn" onclick="nextPage()">Next &rarr;</button>
    <button onclick="toggleFit()">Fit Mode</button>
  </div>
</header>
<div id="viewer" onclick="handleStageClick(event)">
  <img id="page-img" src="" alt="Comic Page">
</div>

<script>
  const totalPages = {{TOTAL_PAGES}};
  const comicTitle = "{{COMIC_TITLE}}";
  let currentPage = 0;

  document.getElementById('title').textContent = comicTitle;
  const img = document.getElementById('page-img');
  const counter = document.getElementById('counter');
  const prevBtn = document.getElementById('prev-btn');
  const nextBtn = document.getElementById('next-btn');

  function render() {
    img.src = '/page/' + currentPage;
    counter.textContent = (currentPage + 1) + ' / ' + totalPages;
    prevBtn.disabled = currentPage === 0;
    nextBtn.disabled = currentPage === totalPages - 1;
    document.getElementById('viewer').scrollTop = 0;

    // Preload next page
    if (currentPage + 1 < totalPages) {
      const preload = new Image();
      preload.src = '/page/' + (currentPage + 1);
    }
  }

  function prevPage() { if (currentPage > 0) { currentPage--; render(); } }
  function nextPage() { if (currentPage < totalPages - 1) { currentPage++; render(); } }
  function toggleFit() { document.body.classList.toggle('fit-width'); }

  function handleStageClick(e) {
    if (e.clientX < window.innerWidth * 0.35) prevPage();
    else nextPage();
  }

  document.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowRight' || e.key === ' ') nextPage();
    if (e.key === 'ArrowLeft') prevPage();
    if (e.key === 'f' || e.key === 'F') toggleFit();
  });

  render();
</script>
</body>
</html>`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "Usage: %s <file.cbz>\n", os.Args[0])
		os.Exit(1)
	}

	cbzPath := os.Args[1]
	comic, err := openCBZ(cbzPath)
	if err != nil {
		log.Fatalf("Failed to open CBZ: %v", err)
	}
	defer comic.Archive.Close()

	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		html := strings.ReplaceAll(viewerHTML, "{{TOTAL_PAGES}}", strconv.Itoa(len(comic.Pages)))
		html = strings.ReplaceAll(html, "{{COMIC_TITLE}}", filepath.Base(cbzPath))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	})

	mux.HandleFunc("/page/", func(w http.ResponseWriter, r *http.Request) {
		idxStr := strings.TrimPrefix(r.URL.Path, "/page/")
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 || idx >= len(comic.Pages) {
			http.NotFound(w, r)
			return
		}

		file := comic.Pages[idx]
		rc, err := file.Open()
		if err != nil {
			http.Error(w, "Error reading page", http.StatusInternalServerError)
			return
		}
		defer rc.Close()

		ext := strings.ToLower(filepath.Ext(file.Name))
		switch ext {
		case ".jpg", ".jpeg":
			w.Header().Set("Content-Type", "image/jpeg")
		case ".png":
			w.Header().Set("Content-Type", "image/png")
		case ".webp":
			w.Header().Set("Content-Type", "image/webp")
		case ".gif":
			w.Header().Set("Content-Type", "image/gif")
		}

		_, _ = io.Copy(w, rc)
	})

	// Bind to a random available localhost port
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("Failed to bind port: %v", err)
	}

	url := fmt.Sprintf("http://%s", listener.Addr().String())
	fmt.Printf("Reading %s (%d pages) at %s\nPress Ctrl+C to quit.\n", filepath.Base(cbzPath), len(comic.Pages), url)

	openBrowser(url)
	log.Fatal(http.Serve(listener, mux))
}
