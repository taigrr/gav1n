// Command genvectors generates small synthetic AV1 streams covering codec
// features into testdata/gen/ using ffmpeg (testsrc input) and aomenc.
//
//	go run ./internal/tools/genvectors [-only name] [-force]
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type vector struct {
	name   string
	width  int
	height int
	frames int
	pixfmt string // ffmpeg pix_fmt for the y4m source
	args   []string
}

var common = []string{"--cpu-used=6", "--end-usage=q", "--cq-level=40", "--kf-max-dist=8", "--lag-in-frames=4"}

var vectors = []vector{
	{"gen-8bit-420.ivf", 96, 64, 6, "yuv420p", nil},
	{"gen-10bit-420.ivf", 96, 64, 6, "yuv420p10le", []string{"--bit-depth=10", "--input-bit-depth=10"}},
	{"gen-12bit-420-p2.ivf", 96, 64, 4, "yuv420p12le", []string{"--profile=2", "--bit-depth=12", "--input-bit-depth=12"}},
	{"gen-8bit-444-p1.ivf", 96, 64, 4, "yuv444p", []string{"--profile=1"}},
	{"gen-10bit-444-p1.ivf", 64, 48, 3, "yuv444p10le", []string{"--profile=1", "--bit-depth=10", "--input-bit-depth=10"}},
	{"gen-8bit-422-p2.ivf", 96, 64, 4, "yuv422p", []string{"--profile=2"}},
	{"gen-10bit-422-p2.ivf", 64, 48, 3, "yuv422p10le", []string{"--profile=2", "--bit-depth=10", "--input-bit-depth=10"}},
	{"gen-8bit-mono.ivf", 96, 64, 4, "yuv420p", []string{"--monochrome"}},
	{"gen-10bit-mono.ivf", 64, 48, 3, "yuv420p10le", []string{"--monochrome", "--bit-depth=10", "--input-bit-depth=10"}},
	{"gen-superres.ivf", 128, 72, 4, "yuv420p", []string{"--superres-mode=1", "--superres-denominator=12", "--superres-kf-denominator=14"}},
	{"gen-screen.ivf", 128, 96, 4, "yuv420p", []string{"--tune-content=screen", "--enable-palette=1", "--enable-intrabc=1"}},
	{"gen-film-grain.ivf", 96, 64, 4, "yuv420p", []string{"--film-grain-test=1"}},
	{"gen-film-grain-10bit.ivf", 96, 64, 3, "yuv420p10le", []string{"--film-grain-test=2", "--bit-depth=10", "--input-bit-depth=10"}},
	{"gen-tiles.ivf", 512, 256, 3, "yuv420p", []string{"--tile-columns=2", "--tile-rows=1", "--sb-size=64"}},
	{"gen-sb128.ivf", 256, 160, 3, "yuv420p", []string{"--sb-size=128"}},
	{"gen-odd-size.ivf", 67, 35, 4, "yuv420p", nil},
	{"gen-allintra.ivf", 96, 64, 3, "yuv420p", []string{"--usage=2"}},
	{"gen-lossless.ivf", 64, 48, 2, "yuv420p", []string{"--lossless=1"}},
}

func main() {
	out := flag.String("out", "testdata/gen", "output directory")
	only := flag.String("only", "", "only generate vectors whose name contains this substring")
	force := flag.Bool("force", false, "regenerate existing files")
	flag.Parse()
	for _, tool := range []string{"ffmpeg", "aomenc"} {
		if _, err := exec.LookPath(tool); err != nil {
			log.Fatalf("%s not found in PATH", tool)
		}
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		log.Fatal(err)
	}
	tmp, err := os.MkdirTemp("", "genvectors")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	failed := 0
	for _, v := range vectors {
		if *only != "" && !strings.Contains(v.name, *only) {
			continue
		}
		dst := filepath.Join(*out, v.name)
		if _, err := os.Stat(dst); err == nil && !*force {
			continue
		}
		if err := generate(tmp, dst, v); err != nil {
			log.Printf("%s: %v", v.name, err)
			failed++
			continue
		}
		log.Printf("generated %s", dst)
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	b, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, b)
	}
	return nil
}

func generate(tmp, dst string, v vector) error {
	src := filepath.Join(tmp, strings.TrimSuffix(v.name, ".ivf")+".y4m")
	err := run("ffmpeg", "-y", "-v", "error", "-f", "lavfi",
		"-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=30", v.width, v.height),
		"-frames:v", fmt.Sprint(v.frames), "-pix_fmt", v.pixfmt, "-strict", "-1", src)
	if err != nil {
		return err
	}
	args := append([]string{}, common...)
	args = append(args, v.args...)
	args = append(args, fmt.Sprintf("--limit=%d", v.frames), "--ivf", "-o", dst, src)
	return run("aomenc", args...)
}
