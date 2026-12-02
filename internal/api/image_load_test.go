package api

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/image"
)

// fakeImageGateway records the nodeID and tag passed to ImageLoad.
type fakeImageGateway struct {
	nodeID int64
	tag    string
	called bool
}

func (g *fakeImageGateway) NodeName(ctx context.Context, nodeID int64) string { return "" }
func (g *fakeImageGateway) NodeEnv(ctx context.Context, nodeID int64) string  { return "" }
func (g *fakeImageGateway) ImageList(ctx context.Context, nodeID int64) ([]image.RawImage, error) {
	return nil, nil
}
func (g *fakeImageGateway) ImagePull(ctx context.Context, nodeID int64, ref, registryAuth string, emit func(progress map[string]any)) error {
	return nil
}
func (g *fakeImageGateway) ImageLoad(ctx context.Context, nodeID int64, tar io.Reader, tag string) (string, error) {
	g.nodeID = nodeID
	g.tag = tag
	g.called = true
	return "sha256:abc123", nil
}
func (g *fakeImageGateway) ImageRemove(ctx context.Context, nodeID int64, ref string) error {
	return nil
}

// P0-4: imageLoadHandler must read node_id and tag from multipart form
// fields, not from the JSON body (which is already drained by ParseMultipartForm).
func TestImageLoadHandlerReadsNodeIDFromMultipart(t *testing.T) {
	gw := &fakeImageGateway{}
	svc := image.NewService(gw, nil)
	handler := imageLoadHandler(svc)

	// Build a multipart request with node_id, tag, and file fields.
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("node_id", "5")
	_ = writer.WriteField("tag", "myimage:latest")
	part, err := writer.CreateFormFile("file", "test.tar")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("dummy-tar"))
	_ = writer.Close()

	req := httptest.NewRequest("POST", "/api/v1/images/load", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	rec := httptest.NewRecorder()
	handler(rec, req)

	if !gw.called {
		t.Fatal("ImageLoad was not called — handler short-circuited")
	}
	if gw.nodeID != 5 {
		t.Errorf("ImageLoad nodeID = %d, want 5 (P0-4: must read from multipart form, not drained JSON body)", gw.nodeID)
	}
	if gw.tag != "myimage:latest" {
		t.Errorf("ImageLoad tag = %q, want %q", gw.tag, "myimage:latest")
	}
	if rec.Code != 201 {
		t.Errorf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
}

// P0-4 variant: omitting node_id must still work (pass 0, not panic).
func TestImageLoadHandlerDefaultsNodeIDZero(t *testing.T) {
	gw := &fakeImageGateway{}
	svc := image.NewService(gw, nil)
	handler := imageLoadHandler(svc)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("tag", "myimage:latest")
	part, _ := writer.CreateFormFile("file", "test.tar")
	_, _ = part.Write([]byte("dummy-tar"))
	_ = writer.Close()

	req := httptest.NewRequest("POST", "/api/v1/images/load", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	rec := httptest.NewRecorder()
	handler(rec, req)

	if !gw.called {
		t.Fatal("ImageLoad not called")
	}
	if gw.nodeID != 0 {
		t.Errorf("nodeID = %d, want 0 when field omitted", gw.nodeID)
	}
	if gw.tag != "myimage:latest" {
		t.Errorf("tag = %q, want myimage:latest", gw.tag)
	}
}

// Ensure the handler doesn't choke on a JSON body mixed with multipart.
func TestImageLoadHandlerIgnoresJSONBody(t *testing.T) {
	gw := &fakeImageGateway{}
	svc := image.NewService(gw, nil)
	handler := imageLoadHandler(svc)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("node_id", "7")
	_ = writer.WriteField("tag", "from-form")
	part, _ := writer.CreateFormFile("file", "test.tar")
	_, _ = part.Write([]byte("dummy-tar"))
	_ = writer.Close()

	req := httptest.NewRequest("POST", "/api/v1/images/load", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	rec := httptest.NewRecorder()
	handler(rec, req)

	if gw.nodeID != 7 {
		t.Errorf("nodeID = %d, want 7 (form field must win over drained body)", gw.nodeID)
	}
	if !strings.Contains(gw.tag, "from-form") {
		t.Errorf("tag = %q, want from-form", gw.tag)
	}
}
