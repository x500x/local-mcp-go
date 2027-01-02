package skydive

import (
	"context"
	"encoding/json"
	"image"
	"testing"
)

func countNonZeroAlpha(img *image.RGBA, r image.Rectangle) int {
	r = r.Intersect(img.Bounds())
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if img.RGBAAt(x, y).A > 0 {
				n++
			}
		}
	}
	return n
}

func TestDrawCanvasShapesRendersRectAndPlatterText(t *testing.T) {
	disp := Rect{X: 0, Y: 0, W: 800, H: 600}
	surf := image.NewRGBA(image.Rect(0, 0, 800, 600))
	green, _ := Colour("#22c55e")

	shapes := []Shape{
		{
			Kind:   "rect",
			Points: [][2]float64{{120, 140}, {420, 260}},
			Width:  4,
			Stroke: green,
			Text:   "Skydive 实时高亮框 Test",
		},
		{
			Kind:   "platter",
			Points: [][2]float64{{120, 340}, {420, 410}},
			Radius: 12,
			Fill:   [4]float64{0.1, 0.1, 0.12, 0.9},
			Text:   "Platter 提示标签",
		},
	}

	DrawCanvasShapes(surf, surf.Bounds(), disp, shapes)

	// Verify green rect border was drawn
	if got := countNonZeroAlpha(surf, image.Rect(118, 138, 422, 146)); got < 50 {
		t.Fatalf("expected rect top border pixels, got %d", got)
	}
	// Verify label pill + text above the rect (y < 138) was drawn!
	if got := countNonZeroAlpha(surf, image.Rect(115, 95, 460, 137)); got < 150 {
		t.Fatalf("expected rect text label pill above top edge, got %d pixels", got)
	}
	// Verify platter contains rendered bright text pixels inside its interior
	whitePixels := 0
	for y := 346; y < 400; y++ {
		for x := 126; x < 410; x++ {
			px := surf.RGBAAt(x, y)
			if px.R > 180 && px.G > 180 && px.B > 180 {
				whitePixels++
			}
		}
	}
	if whitePixels < 30 {
		t.Fatalf("expected bright text pixels inside platter, got %d", whitePixels)
	}
}

func TestDrawInkUsesDesktop1To1CoordinatesByDefault(t *testing.T) {
	mgr := NewManager(t.TempDir(), func() Settings { return Settings{} }, nil)
	defer mgr.Close()

	mock := &mockDrawHost{
		displays: []Display{{ID: 1, Name: "Main", Main: true, Rect: Rect{X: 0, Y: 0, W: 1920, H: 1080}}},
	}
	mgr.mu.Lock()
	eng := &Engine{Host: mock}
	mgr.eng = eng
	mgr.host = mock
	mgr.mu.Unlock()

	raw := json.RawMessage(`{"type":"computer.rect","x1":140,"y1":110,"x2":660,"y2":330,"stroke":"#22c55e","line_width":4,"text":"Box"}`)
	res, err := mgr.DrawInk(context.Background(), []json.RawMessage{raw}, 0)
	if err != nil {
		t.Fatalf("DrawInk failed: %v", err)
	}
	if res.FrameWidth != 1920 || res.FrameHeight != 1080 {
		t.Fatalf("expected 1:1 desktop frame 1920x1080, got %dx%d", res.FrameWidth, res.FrameHeight)
	}
	shapes := mock.canvas.Shapes()
	if len(shapes) != 1 {
		t.Fatalf("expected 1 shape, got %d", len(shapes))
	}
	if shapes[0].Points[0] != [2]float64{140, 110} || shapes[0].Points[1] != [2]float64{660, 330} {
		t.Fatalf("expected exact 1:1 points [140,110]-[660,330], got %+v", shapes[0].Points)
	}
	if shapes[0].Text != "Box" {
		t.Fatalf("expected shape text 'Box', got %q", shapes[0].Text)
	}

	// Verify explicit "frame" coordSpace still uses scaled Skydive frame (1280x720 -> 1.5x scale)
	mock.ClearDrawings()
	resFrame, err := mgr.DrawInkInCoordSpace(context.Background(), []json.RawMessage{raw}, 0, "frame")
	if err != nil {
		t.Fatalf("DrawInkInCoordSpace(frame) failed: %v", err)
	}
	if resFrame.FrameWidth != 1280 || resFrame.FrameHeight != 720 {
		t.Fatalf("expected scaled frame 1280x720, got %dx%d", resFrame.FrameWidth, resFrame.FrameHeight)
	}
	shapes = mock.canvas.Shapes()
	if shapes[0].Points[0] != [2]float64{210, 165} {
		t.Fatalf("expected 1.5x scaled origin [210,165] for frame space, got %+v", shapes[0].Points[0])
	}
}

type mockDrawHost struct {
	Host
	displays []Display
	canvas   Canvas
}

func (m *mockDrawHost) Displays() []Display { return m.displays }
func (m *mockDrawHost) Draw(c Command, f Frame) error {
	return m.canvas.Do(c, f)
}
func (m *mockDrawHost) ClearDrawings() { m.canvas.Clear() }
func (m *mockDrawHost) LetGo()         {}
