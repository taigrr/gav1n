// Command fetchvectors downloads the AV1 conformance vectors listed in
// testdata/vectors/list.txt from the aom-test-data bucket, skipping files
// that already exist.
//
//	go run ./internal/tools/fetchvectors [-filter substr] [-j 4]
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const baseURL = "https://storage.googleapis.com/aom-test-data/"

func main() {
	dir := flag.String("dir", "testdata/vectors", "vector directory containing list.txt")
	filter := flag.String("filter", "", "only fetch names containing this substring")
	jobs := flag.Int("j", 4, "parallel downloads")
	flag.Parse()

	names, err := readList(filepath.Join(*dir, "list.txt"))
	if err != nil {
		log.Fatal(err)
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	work := make(chan string)
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for range max(*jobs, 1) {
		wg.Go(func() {
			for name := range work {
				if err := fetch(client, *dir, name); err != nil {
					mu.Lock()
					failed++
					mu.Unlock()
					log.Printf("%s: %v", name, err)
				}
			}
		})
	}
	for _, n := range names {
		if *filter != "" && !strings.Contains(n, *filter) {
			continue
		}
		if _, err := os.Stat(filepath.Join(*dir, n)); err == nil {
			continue
		}
		work <- n
	}
	close(work)
	wg.Wait()
	if failed > 0 {
		log.Fatalf("%d downloads failed", failed)
	}
}

func readList(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") || strings.ContainsAny(l, "/\\") {
			continue
		}
		out = append(out, l)
	}
	return out, sc.Err()
}

func fetch(c *http.Client, dir, name string) error {
	resp, err := c.Get(baseURL + name)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	tmp, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	log.Printf("fetched %s", name)
	return nil
}
