//go:build integration

package e2e_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

const (
	pushToken = "pushpushpushpushpush"
	roomName  = "Lab K2.05"
	// pageDeadline leaves time for a headless browser without a graphics card.
	pageDeadline = 60 * time.Second
)

type glbNode struct {
	Name        string     `json:"name"`
	Mesh        int        `json:"mesh"`
	Translation [3]float64 `json:"translation"`
	Scale       [3]float64 `json:"scale"`
}

// buildingGLB is a wide and a narrow floor under two rooms, inside walls that hide them.
func buildingGLB(t *testing.T) []byte {
	t.Helper()
	var positions, normals []float32
	var indices []uint16
	for axis := range 3 {
		for _, side := range []float32{-0.5, 0.5} {
			first := uint16(len(positions) / 3)
			for _, corner := range [][2]float32{{-0.5, -0.5}, {0.5, -0.5}, {0.5, 0.5}, {-0.5, 0.5}} {
				var position, normal [3]float32
				position[axis], normal[axis] = side, 2*side
				position[(axis+1)%3], position[(axis+2)%3] = corner[0], corner[1]
				positions, normals = append(positions, position[:]...), append(normals, normal[:]...)
			}
			if side > 0 {
				indices = append(indices, first, first+1, first+2, first, first+2, first+3)
			} else {
				indices = append(indices, first, first+2, first+1, first, first+3, first+2)
			}
		}
	}
	var shape bytes.Buffer
	for _, part := range []any{positions, normals, indices} {
		if err := binary.Write(&shape, binary.LittleEndian, part); err != nil {
			t.Fatal(err)
		}
	}
	document, err := json.Marshal(map[string]any{
		"asset":  map[string]string{"version": "2.0"},
		"scene":  0,
		"scenes": []any{map[string]any{"nodes": []int{0, 1, 2, 3, 4}}},
		"nodes": []glbNode{
			{Name: "Building K", Translation: [3]float64{0, 3, 0}, Scale: [3]float64{13, 7, 7}},
			{Name: "Floor.K1", Translation: [3]float64{0, 0, 0}, Scale: [3]float64{12, 0.2, 6}},
			{Name: "Floor.K2", Translation: [3]float64{0, 3, 0}, Scale: [3]float64{12, 0.2, 6}},
			{Name: "Room K2.05", Translation: [3]float64{-3, 4.4, 0}, Scale: [3]float64{5, 2.4, 5}},
			{Name: "Room K2.06", Translation: [3]float64{3, 4.4, 0}, Scale: [3]float64{5, 2.4, 5}},
		},
		"meshes": []any{map[string]any{"primitives": []any{map[string]any{"attributes": map[string]int{"POSITION": 0, "NORMAL": 1}, "indices": 2}}}},
		"accessors": []any{
			map[string]any{"bufferView": 0, "componentType": 5126, "count": 24, "type": "VEC3", "min": []float64{-0.5, -0.5, -0.5}, "max": []float64{0.5, 0.5, 0.5}},
			map[string]any{"bufferView": 1, "componentType": 5126, "count": 24, "type": "VEC3"},
			map[string]any{"bufferView": 2, "componentType": 5123, "count": 36, "type": "SCALAR"},
		},
		"bufferViews": []any{
			map[string]int{"buffer": 0, "byteOffset": 0, "byteLength": 288},
			map[string]int{"buffer": 0, "byteOffset": 288, "byteLength": 288},
			map[string]int{"buffer": 0, "byteOffset": 576, "byteLength": 72},
		},
		"buffers": []any{map[string]int{"byteLength": shape.Len()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for len(document)%4 != 0 {
		document = append(document, ' ')
	}
	glb := []byte("glTF")
	for _, n := range []int{2, 12 + 8 + len(document) + 8 + shape.Len(), len(document), 0x4E4F534A} {
		glb = binary.LittleEndian.AppendUint32(glb, uint32(n))
	}
	glb = append(glb, document...)
	for _, n := range []int{shape.Len(), 0x004E4942} {
		glb = binary.LittleEndian.AppendUint32(glb, uint32(n))
	}
	return append(glb, shape.Bytes()...)
}

// writeM5Config puts the room under floor k2 and returns the config and model paths.
func writeM5Config(t *testing.T) (config, model string) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"gemel.yaml": `listen: 127.0.0.1:0
sqlite: gemel.db
model: building.yaml
assets: {folder: assets}
sources: [desk.yaml]
`,
		"desk.yaml": `name: desk
push: {token: ` + pushToken + `}
readings:
  - {entity: "urn:ngsi-ld:Room:k205", property: co2, unit: "59", value: a}
  - {entity: "urn:ngsi-ld:Room:k206", property: co2, unit: "59", value: b}
`,
		"building.yaml": `entities:
  - id: urn:ngsi-ld:Building:k
    place: {node: {asset: k.glb, node: Building K}}
  - id: urn:ngsi-ld:Floor:k1
    relationships: {isPartOf: "urn:ngsi-ld:Building:k"}
    place: {node: {asset: k.glb, node: Floor.K1}}
  - id: urn:ngsi-ld:Floor:k2
    relationships: {isPartOf: "urn:ngsi-ld:Building:k"}
    place: {node: {asset: k.glb, node: Floor.K2}}
  - id: urn:ngsi-ld:Room:k206
    relationships: {isPartOf: "urn:ngsi-ld:Floor:k2"}
    place: {node: {asset: k.glb, node: Room K2.06}}
  - id: urn:ngsi-ld:Room:k205
    relationships: {isPartOf: "urn:ngsi-ld:Floor:k2"} # the room of the gate
    place: {node: {asset: k.glb, node: Room K2.05}}
    properties: {name: {value: ` + roomName + `}}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "gemel.yaml"), filepath.Join(dir, "building.yaml")
}

// openBrowser starts the installed Chrome and fails the test on any error that a page reports, such as a blocked file.
func openBrowser(t *testing.T) context.Context {
	t.Helper()
	options := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.Flag("enable-unsafe-swiftshader", true), chromedp.WindowSize(1280, 1100))
	// Ubuntu lets only the packaged Chrome build a sandbox, and Chromium would be found first.
	if path, err := exec.LookPath("google-chrome"); err == nil {
		options = append(options, chromedp.ExecPath(path))
	}
	allocator, cancelAllocator := chromedp.NewExecAllocator(t.Context(), options...)
	t.Cleanup(cancelAllocator)
	ctx, cancel := chromedp.NewContext(allocator)
	t.Cleanup(cancel)
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("start Chrome, which this test needs: %v", err)
	}
	if err := chromedp.Listen(ctx, func(event any) {
		switch e := event.(type) {
		case *log.EventEntryAdded:
			// Chrome also logs an answer such as 404, which the page shows itself.
			if e.Entry.Level == log.EntryLevelError && e.Entry.Source != log.EntrySourceNetwork {
				t.Errorf("the page logged: %s %s", e.Entry.Text, e.Entry.URL)
			}
		case *runtime.EventExceptionThrown:
			t.Errorf("the page threw: %v", e.ExceptionDetails)
		}
	}); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func do(ctx context.Context, t *testing.T, what string, steps ...chromedp.Action[chromedp.Void]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, pageDeadline)
	defer cancel()
	if err := chromedp.Do(ctx, steps...); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func read[T any](ctx context.Context, t *testing.T, what string, action chromedp.Action[T]) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, pageDeadline)
	defer cancel()
	value, err := chromedp.Run(ctx, action)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	return value
}

func screenshot(ctx context.Context, t *testing.T) image.Image {
	t.Helper()
	encoded := read(ctx, t, "take a screenshot", chromedp.CaptureScreenshot())
	img, err := png.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// findInView moves the mouse over the 3D view until it names wanted, as a person would.
func findInView(ctx context.Context, t *testing.T, wanted string) (x, y float64) {
	t.Helper()
	do(ctx, t, "find the 3D view", chromedp.WaitVisible("#view3d canvas"), chromedp.ScrollIntoView("#view3d canvas"))
	view := read(ctx, t, "measure the 3D view", chromedp.Evaluate[map[string]float64](
		`document.querySelector("#view3d canvas").getBoundingClientRect().toJSON()`))
	const steps = 24
	seen := make(map[string]bool)
	for row := range steps {
		for column := range steps {
			x, y = view["x"]+view["width"]*(float64(column)+0.5)/steps, view["y"]+view["height"]*(float64(row)+0.5)/steps
			do(ctx, t, "point at the 3D view", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y))
			name := read(ctx, t, "read the name in the 3D view", chromedp.Evaluate[string](
				`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done(document.getElementById("building-hover").textContent))))`,
				chromedp.EvalAwaitPromise))
			if strings.HasPrefix(name, wanted) {
				return x, y
			}
			seen[name] = true
		}
	}
	t.Fatalf("the 3D view never names %s; it names %v", wanted, seen)
	return 0, 0
}

func colorDistance(a, b image.Image, x, y float64) int {
	r1, g1, b1, _ := a.At(int(x), int(y)).RGBA()
	r2, g2, b2, _ := b.At(int(x), int(y)).RGBA()
	distance := 0
	for _, pair := range [][2]uint32{{r1, r2}, {g1, g2}, {b1, b2}} {
		distance += max(int(pair[0]>>8)-int(pair[1]>>8), int(pair[1]>>8)-int(pair[0]>>8))
	}
	return distance
}

func push(t *testing.T, baseURL, body string) {
	t.Helper()
	if code, answer := request(t, http.MethodPost, baseURL+"/ingest/desk", pushToken, body); code != http.StatusAccepted {
		t.Fatalf("push = %d %s, want 202", code, answer)
	}
}

func TestM5Gate(t *testing.T) {
	gemelBinary := buildBinary(t)
	config, model := writeM5Config(t)
	uploaded := filepath.Join(filepath.Dir(config), "building.glb")
	if err := os.WriteFile(uploaded, buildingGLB(t), 0o600); err != nil {
		t.Fatal(err)
	}
	upload := exec.CommandContext(t.Context(), gemelBinary, "upload", "-config", config, "k.glb", uploaded)
	upload.Dir = filepath.Dir(config)
	if output, err := upload.CombinedOutput(); err != nil {
		t.Fatalf("gemel upload: %v %s", err, output)
	}

	t.Run("a reading colors its room and a click shows its history", func(t *testing.T) {
		baseURL := runBinary(t, gemelBinary, config)
		push(t, baseURL, `{"a": 500, "b": 900}`)
		ctx := openBrowser(t)
		do(ctx, t, "open the viewer", chromedp.Navigate(baseURL))
		x, y := findInView(ctx, t, roomName)
		before := screenshot(ctx, t)

		push(t, baseURL, `{"a": 2000, "b": 900}`)
		waitFor(t, pageDeadline, "new color of the room", func() (bool, string) {
			distance := colorDistance(before, screenshot(ctx, t), x, y)
			return distance > 150, fmt.Sprintf("color distance %d", distance)
		})

		do(ctx, t, "click the room", chromedp.MouseClickXY(x, y), chromedp.WaitVisible("#chart svg"))
		if title := read(ctx, t, "read the selected entity", chromedp.Text("#entity-name")); title != roomName {
			t.Errorf("the click selected %q, want %q", title, roomName)
		}
		requireTwoReadings(ctx, t)
	})

	replaceInFile(t, model, `isPartOf: "urn:ngsi-ld:Floor:k2"} # the room of the gate`, `isPartOf: "urn:ngsi-ld:Floor:k1"}`)

	t.Run("the room moves and keeps its history", func(t *testing.T) {
		baseURL := runBinary(t, gemelBinary, config)
		ctx := openBrowser(t)
		const roomOf = `#tree details[data-id="urn:ngsi-ld:Floor:%s"] a[data-id="` + roomURN + `"]`
		do(ctx, t, "find the room under its new floor", chromedp.Navigate(baseURL+"/?id="+roomURN),
			chromedp.WaitVisible(fmt.Sprintf(roomOf, "k1")), chromedp.WaitVisible("#chart svg"))
		left := read(ctx, t, "look under the old floor", chromedp.Evaluate[int](fmt.Sprintf("document.querySelectorAll(`"+roomOf+"`).length", "k2")))
		if left != 0 {
			t.Error("the room is still under its old floor")
		}
		requireTwoReadings(ctx, t)
	})
}

func TestAdminManagesFilesInTheViewer(t *testing.T) {
	config, _ := writeM5Config(t)
	const adminToken = "adminadminadminadmin"
	replaceInFile(t, config, "sources:", `auth:
  publicURL: http://127.0.0.1
  apiKeys: [{name: admin, token: `+adminToken+`, grants: [{role: admin}]}]
sources:`)
	plan := filepath.Join(t.TempDir(), "k.glb")
	if err := os.WriteFile(plan, buildingGLB(t), 0o600); err != nil {
		t.Fatal(err)
	}
	baseURL := runBinary(t, buildBinary(t), config)
	ctx := openBrowser(t)
	headers := network.Headers{"Authorization": "Bearer " + adminToken}
	if _, err := chromedp.Call(ctx, network.SetExtraHTTPHeaders, network.SetExtraHTTPHeadersParams{Headers: headers}); err != nil {
		t.Fatal(err)
	}
	do(ctx, t, "upload the file", chromedp.Navigate(baseURL), chromedp.Click("#files-button"),
		chromedp.SetUploadFiles("#file", []string{plan}), chromedp.Click("#upload button"),
		chromedp.WaitVisible(`#files-list button[data-name="k.glb"]`), chromedp.WaitVisible("#view3d canvas"))
	do(ctx, t, "open the viewer again", chromedp.Navigate(baseURL), chromedp.WaitVisible("#view3d canvas"))
	_ = read(ctx, t, "accept every question", chromedp.Evaluate[any](`window.confirm = () => true`))
	do(ctx, t, "delete the file", chromedp.Click("#files-button"), chromedp.Click(`#files-list button[data-name="k.glb"]`),
		chromedp.WaitNotPresent(`#files-list button[data-name="k.glb"]`), chromedp.WaitNotVisible("#view3d"))
	waitFor(t, pageDeadline, "word that the file is not uploaded yet", func() (bool, string) {
		status := read(ctx, t, "read the status", chromedp.Evaluate[string](`document.getElementById("building-status").textContent`))
		return strings.Contains(status, "not uploaded yet"), status
	})
}

// requireTwoReadings reads the table under the chart, newest first; the language of the browser decides how it groups digits.
func requireTwoReadings(ctx context.Context, t *testing.T) {
	t.Helper()
	title := read(ctx, t, "read the title of the history", chromedp.Text("#history-title"))
	values := read(ctx, t, "read the history", chromedp.Evaluate[[]string](
		`[...document.querySelectorAll("#points td:nth-child(2)")].map((cell) => cell.textContent.replace(/\D/g, ""))`))
	if title != "co2 (ppm)" || len(values) != 2 || values[0] != "2000" || values[1] != "500" {
		t.Errorf("history %q holds %q, want co2 with 2000 and 500", title, values)
	}
}
