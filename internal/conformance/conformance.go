// Package conformance is a test harness that compares decoder output with
// reference output produced by the external aomdec binary.
//
// Reference results are cached under testdata/ref/<vector>/ (gitignored):
// one raw file per output frame (as written by aomdec --rawvideo, i.e.
// planar Y,U,V; 16-bit little-endian samples for bit depth > 8) plus a
// meta.txt describing the format and per-frame MD5s.
package conformance

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/taigrr/gav1n/ivf"
	"github.com/taigrr/gav1n/obu"
)

// Format describes the sample layout of reference frames.
type Format struct {
	BitDepth int // 8, 10 or 12
	// SubX, SubY are chroma subsampling shifts; Mono means no chroma.
	SubX, SubY int
	Mono       bool
}

// BytesPerSample returns 1 or 2.
func (f Format) BytesPerSample() int {
	if f.BitDepth > 8 {
		return 2
	}
	return 1
}

// PlaneDims returns width and height of plane p for a w x h frame.
func (f Format) PlaneDims(p, w, h int) (int, int) {
	if p == 0 {
		return w, h
	}
	if f.Mono {
		return 0, 0
	}
	return (w + f.SubX) >> f.SubX, (h + f.SubY) >> f.SubY
}

// FrameSize returns the raw size of a w x h frame.
func (f Format) FrameSize(w, h int) int {
	n := 0
	for p := range 3 {
		pw, ph := f.PlaneDims(p, w, h)
		n += pw * ph
	}
	return n * f.BytesPerSample()
}

// RefFrame is one reference output frame.
type RefFrame struct {
	Width, Height int
	MD5           string
	Path          string
}

// Data reads the raw frame.
func (r RefFrame) Data() ([]byte, error) { return os.ReadFile(r.Path) }

// Ref is the cached reference decode of a vector.
type Ref struct {
	Name   string
	Format Format
	Frames []RefFrame
}

var (
	rootOnce sync.Once
	rootDir  string
	rootErr  error
)

// RepoRoot returns the module root directory (containing go.mod).
func RepoRoot() (string, error) {
	rootOnce.Do(func() {
		dir, err := os.Getwd()
		if err != nil {
			rootErr = err
			return
		}
		for {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				rootDir = dir
				return
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				rootErr = errors.New("conformance: go.mod not found")
				return
			}
			dir = parent
		}
	})
	return rootDir, rootErr
}

// VectorPath resolves a vector name: absolute/relative existing paths are
// used as-is, otherwise testdata/vectors/<name> then testdata/gen/<name>.
func VectorPath(name string) (string, error) {
	if _, err := os.Stat(name); err == nil {
		return name, nil
	}
	root, err := RepoRoot()
	if err != nil {
		return "", err
	}
	for _, d := range []string{"vectors", "gen"} {
		p := filepath.Join(root, "testdata", d, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("conformance: vector %q not found", name)
}

// ListVectors returns the names of all .ivf files in testdata/vectors and
// testdata/gen.
func ListVectors() ([]string, error) {
	root, err := RepoRoot()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range []string{"vectors", "gen"} {
		m, _ := filepath.Glob(filepath.Join(root, "testdata", d, "*.ivf"))
		for _, p := range m {
			out = append(out, filepath.Base(p))
		}
	}
	sort.Strings(out)
	return out, nil
}

var refMu sync.Mutex

func formatFromPixFmt(s string) (Format, error) {
	s = strings.TrimSpace(s)
	f := Format{BitDepth: 8}
	if m := regexp.MustCompile(`(\d+)(le|be)$`).FindStringSubmatch(s); m != nil {
		f.BitDepth, _ = strconv.Atoi(m[1])
	}
	switch {
	case strings.HasPrefix(s, "gray"):
		f.Mono = true
	case strings.HasPrefix(s, "yuv420"):
		f.SubX, f.SubY = 1, 1
	case strings.HasPrefix(s, "yuv422"):
		f.SubX = 1
	case strings.HasPrefix(s, "yuv444"), strings.HasPrefix(s, "gbr"):
	default:
		return f, fmt.Errorf("conformance: unknown pix_fmt %q", s)
	}
	return f, nil
}

func probeFormat(path string) (Format, error) {
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=pix_fmt", "-of", "csv=p=0", path).Output()
	if err != nil {
		return Format{}, fmt.Errorf("conformance: ffprobe %s: %w", path, err)
	}
	return formatFromPixFmt(string(out))
}

// ExtraArgs maps vector names to additional aomdec arguments (e.g.
// "--annexb", "--all-layers", "--oppoint=N"). Tests may set entries.
var ExtraArgs = map[string][]string{}

var extraMu sync.Mutex

var frameFileRE = regexp.MustCompile(`^f-(\d+)x(\d+)-(\d+)\.yuv$`)

// md5LineRE matches a libaom test vector .md5 line: the md5 of one frame
// as written by aomdec --rawvideo (i420 framing; 16-bit little-endian
// samples above 8 bits; monochrome with neutral chroma planes).
var md5LineRE = regexp.MustCompile(`^([0-9a-f]{32})\s+\S*-(\d+)x(\d+)-(\d+)\.i420$`)

// loadMD5 builds a reference from the libaom .md5 file shipped with a
// conformance vector (used when aomdec is unavailable). Its frames have no
// raw data, so a mismatch reports only the frame.
func loadMD5(name, path string) (*Ref, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	r := &Ref{Name: name}
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		m := md5LineRE.FindStringSubmatch(strings.TrimSpace(sc.Text()))
		if m == nil {
			continue
		}
		w, _ := strconv.Atoi(m[2])
		h, _ := strconv.Atoi(m[3])
		r.Frames = append(r.Frames, RefFrame{Width: w, Height: h, MD5: m[1]})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(r.Frames) == 0 {
		return nil, errors.New("conformance: empty .md5")
	}
	return r, nil
}

// Reference returns the reference decode of vector name, running aomdec and
// caching under testdata/ref/<name>/ when not already present.
func Reference(name string) (*Ref, error) {
	refMu.Lock()
	defer refMu.Unlock()
	src, err := VectorPath(name)
	if err != nil {
		return nil, err
	}
	root, err := RepoRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "testdata", "ref", filepath.Base(name))
	meta := filepath.Join(dir, "meta.txt")
	if r, err := loadMeta(name, dir, meta); err == nil {
		return r, nil
	}
	if _, err := exec.LookPath("aomdec"); err != nil {
		md := src + ".md5"
		if base, ok := strings.CutSuffix(filepath.Base(name), AnnexBSuffix); ok {
			// an Annex B conversion decodes like its IVF source vector
			if p, err := VectorPath(base); err == nil {
				md = p + ".md5"
			}
		}
		if r, merr := loadMD5(name, md); merr == nil {
			return r, nil
		}
		return nil, fmt.Errorf("conformance: aomdec not found and no .md5: %w", err)
	}
	f, err := probeFormat(src)
	if err != nil {
		return nil, err
	}
	// Generate into a private temporary directory and publish it with an
	// atomic rename, so concurrent test processes (go test runs packages in
	// parallel) never see or clobber each other's partial output.
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+".tmp-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	args := []string{"--rawvideo", "-o", filepath.Join(tmp, "f-%wx%h-%6.yuv")}
	extraMu.Lock()
	args = append(args, ExtraArgs[filepath.Base(name)]...)
	extraMu.Unlock()
	args = append(args, src)
	cmd := exec.Command("aomdec", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		os.RemoveAll(tmp)
		return nil, fmt.Errorf("conformance: aomdec %s: %w: %s", name, err, stderr.String())
	}
	ents, err := os.ReadDir(tmp)
	if err != nil {
		return nil, err
	}
	type ent struct {
		idx, w, h int
		file      string
	}
	var files []ent
	for _, e := range ents {
		m := frameFileRE.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		i, _ := strconv.Atoi(m[3])
		files = append(files, ent{i, w, h, e.Name()})
	}
	sort.Slice(files, func(a, b int) bool { return files[a].idx < files[b].idx })
	if f.Mono && len(files) > 0 {
		// aomdec writes monochrome as 4:2:0 with neutral chroma planes.
		if st, err := os.Stat(filepath.Join(tmp, files[0].file)); err == nil {
			alt := Format{BitDepth: f.BitDepth, SubX: 1, SubY: 1}
			if int(st.Size()) == alt.FrameSize(files[0].w, files[0].h) {
				f = alt
			}
		}
	}
	var mb strings.Builder
	fmt.Fprintf(&mb, "format %d %d %d %t\n", f.BitDepth, f.SubX, f.SubY, f.Mono)
	for _, e := range files {
		data, err := os.ReadFile(filepath.Join(tmp, e.file))
		if err != nil {
			return nil, err
		}
		if len(data) != f.FrameSize(e.w, e.h) {
			os.RemoveAll(tmp)
			return nil, fmt.Errorf("conformance: %s frame %d size %d, want %d", name, e.idx, len(data), f.FrameSize(e.w, e.h))
		}
		sum := md5.Sum(data)
		fmt.Fprintf(&mb, "frame %s %d %d %s\n", e.file, e.w, e.h, hex.EncodeToString(sum[:]))
	}
	if err := os.WriteFile(filepath.Join(tmp, "meta.txt"), []byte(mb.String()), 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		// Another process published the same reference first.
		if _, serr := os.Stat(meta); serr != nil {
			return nil, err
		}
	}
	return loadMeta(name, dir, meta)
}

func loadMeta(name, dir, path string) (*Ref, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	r := &Ref{Name: name}
	sc := bufio.NewScanner(fh)
	gotFormat := false
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		switch {
		case len(fs) == 5 && fs[0] == "format":
			r.Format.BitDepth, _ = strconv.Atoi(fs[1])
			r.Format.SubX, _ = strconv.Atoi(fs[2])
			r.Format.SubY, _ = strconv.Atoi(fs[3])
			r.Format.Mono = fs[4] == "true"
			gotFormat = true
		case len(fs) == 5 && fs[0] == "frame":
			w, _ := strconv.Atoi(fs[2])
			h, _ := strconv.Atoi(fs[3])
			r.Frames = append(r.Frames, RefFrame{Width: w, Height: h, MD5: fs[4], Path: filepath.Join(dir, fs[1])})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if !gotFormat {
		return nil, errors.New("conformance: bad meta.txt")
	}
	return r, nil
}

// Mismatch locates the first differing sample.
type Mismatch struct {
	Frame, Plane, X, Y int
	Got, Want          int
}

func (m Mismatch) String() string {
	return fmt.Sprintf("frame %d plane %d at (%d,%d): got %d want %d", m.Frame, m.Plane, m.X, m.Y, m.Got, m.Want)
}

// Diff compares one raw frame against the reference and returns the first
// mismatching sample, or nil when equal. A length mismatch is reported via
// error.
func Diff(f Format, frameIdx, w, h int, got, want []byte) (*Mismatch, error) {
	if len(got) != len(want) {
		return nil, fmt.Errorf("frame %d: size %d, want %d (%dx%d)", frameIdx, len(got), len(want), w, h)
	}
	if bytes.Equal(got, want) {
		return nil, nil
	}
	bps := f.BytesPerSample()
	off := 0
	for p := range 3 {
		pw, ph := f.PlaneDims(p, w, h)
		n := pw * ph * bps
		g, wt := got[off:off+n], want[off:off+n]
		off += n
		if bytes.Equal(g, wt) {
			continue
		}
		for i := 0; i < pw*ph; i++ {
			var gv, wv int
			if bps == 1 {
				gv, wv = int(g[i]), int(wt[i])
			} else {
				gv = int(g[2*i]) | int(g[2*i+1])<<8
				wv = int(wt[2*i]) | int(wt[2*i+1])<<8
			}
			if gv != wv {
				return &Mismatch{Frame: frameIdx, Plane: p, X: i % pw, Y: i / pw, Got: gv, Want: wv}, nil
			}
		}
	}
	return nil, errors.New("conformance: inconsistent diff")
}

// Compare decodes vector name with decode and compares every output frame
// with the aomdec reference, failing t at the first mismatching
// frame/plane/position. The test is skipped if the reference cannot be
// produced (vector or aomdec missing).
func Compare(t testing.TB, name string, decode func(ivfData []byte) ([][]byte, error)) {
	t.Helper()
	ref, err := Reference(name)
	if err != nil {
		t.Skipf("no reference for %s: %v", name, err)
	}
	src, err := VectorPath(name)
	if err != nil {
		t.Skip(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := decode(data)
	if err != nil {
		t.Errorf("%s: decode error after %d frames: %v", name, len(frames), err)
	}
	n := min(len(frames), len(ref.Frames))
	for i := range n {
		rf := ref.Frames[i]
		sum := md5.Sum(frames[i])
		if hex.EncodeToString(sum[:]) == rf.MD5 || rf.Path == "" && monoMD5(frames[i], rf) {
			continue
		}

		if rf.Path == "" {
			t.Fatalf("%s: frame %d md5 %s, want %s (.md5 reference)", name, i, hex.EncodeToString(sum[:]), rf.MD5)
		}
		want, err := rf.Data()
		if err != nil {
			t.Fatal(err)
		}
		m, err := Diff(ref.Format, i, rf.Width, rf.Height, frames[i], want)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if m != nil {
			t.Fatalf("%s: %s", name, m)
		}
	}
	if len(frames) != len(ref.Frames) {
		t.Fatalf("%s: got %d frames, want %d", name, len(frames), len(ref.Frames))
	}
}

// AnnexBSuffix is appended to a vector name by AnnexBVector.
const AnnexBSuffix = ".annexb.obu"

// AnnexBVector converts the IVF vector name to an Annex B bitstream cached
// under testdata/ref/annexb/ and returns its name (usable with Reference
// and Compare). Its aomdec reference is produced with --annexb.
func AnnexBVector(name string) (string, error) {
	src, err := VectorPath(name)
	if err != nil {
		return "", err
	}
	root, err := RepoRoot()
	if err != nil {
		return "", err
	}
	base := filepath.Base(name) + AnnexBSuffix
	dst := filepath.Join(root, "testdata", "ref", "annexb", base)
	extraMu.Lock()
	ExtraArgs[base] = []string{"--annexb"}
	extraMu.Unlock()
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	r, err := ivf.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	var out []byte
	for {
		f, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if out, err = obu.AppendAnnexBTemporalUnit(out, f.Data); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), base+".tmp-")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return dst, os.Rename(tmp.Name(), dst)
}

// monoBitDepth guesses the bit depth of 16-bit little-endian samples from
// their maximum (10 unless a sample needs 12 bits).
func monoBitDepth(b []byte) int {
	for i := 0; i+1 < len(b); i += 2 {
		if int(b[i])|int(b[i+1])<<8 >= 1<<10 {
			return 12
		}
	}
	return 10
}

// monoMD5 reports whether a monochrome frame (luma only) matches a libaom
// .md5 entry, which hashes the luma plane followed by neutral 4:2:0 chroma.
func monoMD5(frame []byte, rf RefFrame) bool {
	for bps := 1; bps <= 2; bps++ {
		if len(frame) != rf.Width*rf.Height*bps {
			continue
		}
		c := ((rf.Width + 1) / 2) * ((rf.Height + 1) / 2)
		buf := append([]byte(nil), frame...)
		v := 0x80
		if bps == 2 {
			v = 1 << uint(monoBitDepth(frame)-1)
		}
		for k := 0; k < 2*c; k++ {
			if bps == 1 {
				buf = append(buf, byte(v))
			} else {
				buf = append(buf, byte(v), byte(v>>8))
			}
		}
		if ms := md5.Sum(buf); hex.EncodeToString(ms[:]) == rf.MD5 {
			return true
		}
	}
	return false
}
