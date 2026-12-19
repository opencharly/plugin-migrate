package migrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const runTestCallID = "0123456789abcdef0123456789abcdef"

func startRunTestServer(t *testing.T) pb.CharlyClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterCharlyServer(server, NewServer())
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///migrate-run-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewCharlyClient(conn)
}

func runHeaderJSON(callID string) []byte {
	return []byte(`{"call_id":"` + callID + `","key":"subcommand:migrate","project":"sha256:` + strings.Repeat("b", 64) + `","deadline":"1m"}`)
}

func migrateRunInput(t *testing.T, cfg map[string]any) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"config": cfg})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func callRun(t *testing.T, client pb.CharlyClient, input []byte) ([]*pb.TerminalFrame, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := client.Run(ctx)
	if err != nil {
		t.Fatalf("open Run stream: %v", err)
	}
	if err := stream.Send(&pb.TerminalFrame{HeaderJson: runHeaderJSON(runTestCallID), CallId: runTestCallID, InputJson: input}); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("send first frame: %v", err)
	}
	if err := stream.CloseSend(); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("close send: %v", err)
	}
	var frames []*pb.TerminalFrame
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return frames, nil
		}
		if err != nil {
			return frames, err
		}
		frames = append(frames, frame)
	}
}

type decodedRun struct {
	stdout     bytes.Buffer
	stderr     bytes.Buffer
	exitStatus int
	exitSeen   bool
}

func decodeRunFrames(t *testing.T, frames []*pb.TerminalFrame, callID string) decodedRun {
	t.Helper()
	var got decodedRun
	for i, frame := range frames {
		if frame.GetCallId() != callID {
			t.Fatalf("frame %d call_id = %q, want %q", i, frame.GetCallId(), callID)
		}
		payload := frame.GetStreamJson()
		if len(payload) == 0 {
			t.Fatalf("frame %d carries no stream_json", i)
		}
		var arm struct {
			Chunk *struct {
				Stream string `json:"stream"`
				Data   []byte `json:"data"`
			} `json:"chunk"`
			Exit *struct {
				ExitStatus int `json:"exit_status"`
			} `json:"exit"`
		}
		if err := json.Unmarshal(payload, &arm); err != nil {
			t.Fatalf("frame %d stream_json %q: %v", i, payload, err)
		}
		if (arm.Chunk == nil) == (arm.Exit == nil) {
			t.Fatalf("frame %d must carry exactly one of chunk or exit: %s", i, payload)
		}
		if got.exitSeen {
			t.Fatalf("frame %d follows the exit arm", i)
		}
		if arm.Chunk != nil {
			switch arm.Chunk.Stream {
			case "stdout":
				got.stdout.Write(arm.Chunk.Data)
			case "stderr":
				got.stderr.Write(arm.Chunk.Data)
			default:
				t.Fatalf("frame %d chunk stream = %q, want stdout or stderr", i, arm.Chunk.Stream)
			}
			continue
		}
		got.exitSeen = true
		got.exitStatus = arm.Exit.ExitStatus
	}
	if !got.exitSeen {
		t.Fatalf("stream ended without an exit arm: %v", frames)
	}
	return got
}

func writeRunProject(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "charly.yml")
	if err := os.WriteFile(root, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, root
}

const oldShapeProject = "discover:\n    - path: candy\n      recursive: true\nversion: 2026.240.1943\n"

func TestRunMigratesOldShapeAndStreamsTerminalFrames(t *testing.T) {
	dir, root := writeRunProject(t, oldShapeProject)
	client := startRunTestServer(t)
	frames, err := callRun(t, client, migrateRunInput(t, map[string]any{"dir": dir, "project_only": true}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := decodeRunFrames(t, frames, runTestCallID)
	if got.exitStatus != 0 {
		t.Fatalf("exit_status = %d, want 0; stderr=%q", got.exitStatus, got.stderr.String())
	}
	if got.stderr.Len() == 0 {
		t.Fatalf("no stderr chunk arm streamed; stdout=%q", got.stdout.String())
	}
	if !strings.Contains(got.stderr.String(), "applied strip-version-stamp") || !strings.Contains(got.stderr.String(), "migrated") {
		t.Fatalf("stderr chunks = %q, want the migration progress", got.stderr.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "version:") {
		t.Fatalf("old version stamp survived:\n%s", after)
	}
	if !strings.Contains(string(after), "discover:") {
		t.Fatalf("project content was lost:\n%s", after)
	}
}

func TestRunDryRunTouchesNothing(t *testing.T) {
	dir, root := writeRunProject(t, oldShapeProject)
	client := startRunTestServer(t)
	frames, err := callRun(t, client, migrateRunInput(t, map[string]any{"dir": dir, "project_only": true, "dry_run": true}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := decodeRunFrames(t, frames, runTestCallID)
	if got.exitStatus != 0 {
		t.Fatalf("exit_status = %d, want 0; stderr=%q", got.exitStatus, got.stderr.String())
	}
	if !strings.Contains(got.stderr.String(), "(dry-run — no files were modified)") {
		t.Fatalf("stderr chunks = %q, want the dry-run trailer", got.stderr.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != oldShapeProject {
		t.Fatalf("dry-run changed the project:\n%s", after)
	}
	if _, err := os.Stat(filepath.Join(dir, ".charly")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created .charly state (stat err=%v)", err)
	}
}

func TestRunQuietSuppressesProgress(t *testing.T) {
	dir, root := writeRunProject(t, oldShapeProject)
	client := startRunTestServer(t)
	frames, err := callRun(t, client, migrateRunInput(t, map[string]any{"dir": dir, "project_only": true, "quiet": true}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := decodeRunFrames(t, frames, runTestCallID)
	if got.exitStatus != 0 {
		t.Fatalf("exit_status = %d, want 0; stderr=%q", got.exitStatus, got.stderr.String())
	}
	if got.stdout.Len() != 0 || got.stderr.Len() != 0 {
		t.Fatalf("quiet run streamed output: stdout=%q stderr=%q", got.stdout.String(), got.stderr.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "version:") {
		t.Fatalf("quiet run did not migrate the project:\n%s", after)
	}
}

func TestRunNoOpProjectExitsZero(t *testing.T) {
	body := "discover:\n    - path: candy\n      recursive: true\n"
	dir, root := writeRunProject(t, body)
	client := startRunTestServer(t)
	frames, err := callRun(t, client, migrateRunInput(t, map[string]any{"dir": dir, "project_only": true}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := decodeRunFrames(t, frames, runTestCallID)
	if got.exitStatus != 0 {
		t.Fatalf("exit_status = %d, want 0; stderr=%q", got.exitStatus, got.stderr.String())
	}
	if !strings.Contains(got.stderr.String(), "nothing to migrate") {
		t.Fatalf("stderr chunks = %q, want 'nothing to migrate'", got.stderr.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != body {
		t.Fatalf("no-op run changed the project:\n%s", after)
	}
}

func TestRunRejectsMalformedInput(t *testing.T) {
	cases := []struct {
		name  string
		input []byte
		field string
	}{
		{"missing config", []byte(`{}`), "config"},
		{"unknown top-level field", []byte(`{"config":{},"caller":"someone"}`), "caller"},
		{"unknown config field", []byte(`{"config":{"force":true}}`), "force"},
		{"bad config type", []byte(`{"config":{"dry_run":"yes"}}`), "dry_run"},
		{"null config", []byte(`{"config":null}`), "config"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, root := writeRunProject(t, oldShapeProject)
			t.Chdir(dir)
			client := startRunTestServer(t)
			frames, err := callRun(t, client, tc.input)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("Run error = %v (code %v), want InvalidArgument", err, status.Code(err))
			}
			if msg := status.Convert(err).Message(); !strings.Contains(msg, tc.field) {
				t.Fatalf("error message %q does not name field %q", msg, tc.field)
			}
			if len(frames) != 0 {
				t.Fatalf("malformed input produced %d frames: %v", len(frames), frames)
			}
			after, err := os.ReadFile(root)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != oldShapeProject {
				t.Fatalf("malformed input changed the project:\n%s", after)
			}
		})
	}
}

func TestRunReportsEngineFailureAsExitOne(t *testing.T) {
	body := "discover:\n    - path: candy\n      recursive: true\ndefaults:\n    readiness: 5s\n"
	dir, root := writeRunProject(t, body)
	client := startRunTestServer(t)
	frames, err := callRun(t, client, migrateRunInput(t, map[string]any{"dir": dir, "project_only": true, "dry_run": true}))
	if err != nil {
		t.Fatalf("Run transport error: %v", err)
	}
	got := decodeRunFrames(t, frames, runTestCallID)
	if got.exitStatus != 1 {
		t.Fatalf("exit_status = %d, want 1; stderr=%q", got.exitStatus, got.stderr.String())
	}
	if !strings.Contains(got.stderr.String(), "defaults.readiness") {
		t.Fatalf("stderr chunks = %q, want the engine error", got.stderr.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != body {
		t.Fatalf("failing dry-run changed the project:\n%s", after)
	}
}
