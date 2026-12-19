package migrate

// run.go — the subcommand role's `run` row (DESIGN §4.2, DESIGN.cue `run: {role:
// "subcommand", input: #RunInput, output: #Done, stream: true}`): a bidirectional
// terminal stream. The first frame carries the signed #CallHeader and the #RunInput
// JSON (`{"config": #MigrateConfig}`); the server streams progress as `chunk` arms on
// stderr and finishes with an `exit` arm carrying the command's exit status.

import (
	"encoding/json"
	"fmt"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	sdkschema "github.com/opencharly/spec/schema"
	"github.com/opencharly/spec/schemaconcat"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// runSchema holds the host base schema (for #RunInput) and this plugin's served schema
// (for #MigrateConfig) compiled once, so the Run row validates its input against the
// same definitions the host splices.
var (
	runSchemaOnce    sync.Once
	runSchemaErr     error
	runSchemaCtx     *cue.Context
	runInputDef      cue.Value
	migrateConfigDef cue.Value
)

func compileRunSchema() error {
	runSchemaOnce.Do(func() {
		baseBody, _, err := schemaconcat.ConcatSchema(sdkschema.FS, ".", nil)
		if err != nil {
			runSchemaErr = fmt.Errorf("compile base schema: %w", err)
			return
		}
		pluginBody, _, err := schemaconcat.ConcatSchema(schemaFS, "schema", nil)
		if err != nil {
			runSchemaErr = fmt.Errorf("compile plugin schema: %w", err)
			return
		}
		ctx := cuecontext.New()
		root := ctx.CompileString(baseBody + "\n" + pluginBody)
		if err := root.Err(); err != nil {
			runSchemaErr = fmt.Errorf("compile run schema: %w", err)
			return
		}
		runInputDef = root.LookupPath(cue.ParsePath("#RunInput"))
		if !runInputDef.Exists() {
			runSchemaErr = fmt.Errorf("run schema: #RunInput is absent")
			return
		}
		migrateConfigDef = root.LookupPath(cue.ParsePath("#MigrateConfig"))
		if !migrateConfigDef.Exists() {
			runSchemaErr = fmt.Errorf("run schema: #MigrateConfig is absent")
			return
		}
		runSchemaCtx = ctx
	})
	return runSchemaErr
}

// parseRunInput validates the row's input JSON against #RunInput and its config against
// #MigrateConfig (closed, so unknown fields are refused, naming the field).
func parseRunInput(raw []byte) (MigrateConfig, error) {
	if err := compileRunSchema(); err != nil {
		return MigrateConfig{}, status.Error(codes.Internal, err.Error())
	}
	input := runSchemaCtx.CompileBytes(raw)
	if err := input.Err(); err != nil {
		return MigrateConfig{}, status.Errorf(codes.InvalidArgument, "subcommand:migrate run input: %v", err)
	}
	if err := runInputDef.Unify(input).Validate(cue.Concrete(true)); err != nil {
		return MigrateConfig{}, status.Errorf(codes.InvalidArgument, "invalid subcommand:migrate run input: %v", err)
	}
	var wrapped struct {
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return MigrateConfig{}, status.Errorf(codes.InvalidArgument, "subcommand:migrate run input: config: %v", err)
	}
	if len(wrapped.Config) == 0 {
		return MigrateConfig{}, status.Error(codes.InvalidArgument, "invalid subcommand:migrate run input: #RunInput.config: field is required")
	}
	configInput := runSchemaCtx.CompileBytes(wrapped.Config)
	if err := configInput.Err(); err != nil {
		return MigrateConfig{}, status.Errorf(codes.InvalidArgument, "subcommand:migrate run config: %v", err)
	}
	if err := migrateConfigDef.Unify(configInput).Validate(cue.Concrete(true)); err != nil {
		return MigrateConfig{}, status.Errorf(codes.InvalidArgument, "invalid subcommand:migrate run config: %v", err)
	}
	var cfg MigrateConfig
	if err := json.Unmarshal(wrapped.Config, &cfg); err != nil {
		return MigrateConfig{}, status.Errorf(codes.InvalidArgument, "subcommand:migrate run config: %v", err)
	}
	return cfg, nil
}

// Run serves the subcommand role's terminal row. The call header is validated by
// sdk.ReceiveTerminalCall (D-PROTO-12); the input JSON is validated against #RunInput
// and #MigrateConfig; the engine's progress streams as stderr chunk arms and the call
// ends with an exit arm. A failing engine writes its error on stderr and exits 1.
func (*server) Run(stream pb.Charly_RunServer) error {
	call, err := sdk.ReceiveTerminalCall(stream)
	if err != nil {
		return err
	}
	cfg, err := parseRunInput(call.Input())
	if err != nil {
		return err
	}
	callID := string(call.Header().CallID)
	out := &runTerminal{stream: stream, callID: callID}
	exitStatus := 0
	if err := runMigrate(cfg, out); err != nil {
		exitStatus = 1
		if _, werr := fmt.Fprintln(out, err); werr != nil {
			return werr
		}
	}
	if out.err != nil {
		return out.err
	}
	return sendArm(stream, callID, exitArm{Exit: exitPayload{ExitStatus: exitStatus}})
}

type streamChunk struct {
	Stream string `json:"stream"`
	Data   []byte `json:"data"`
}

type chunkArm struct {
	Chunk streamChunk `json:"chunk"`
}

type exitPayload struct {
	ExitStatus int `json:"exit_status"`
}

type exitArm struct {
	Exit exitPayload `json:"exit"`
}

// runTerminal maps the engine's stderr output onto #Stream chunk arms.
type runTerminal struct {
	stream pb.Charly_RunServer
	callID string
	err    error
}

func (t *runTerminal) Write(p []byte) (int, error) {
	if t.err != nil {
		return 0, t.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if err := sendArm(t.stream, t.callID, chunkArm{Chunk: streamChunk{Stream: "stderr", Data: p}}); err != nil {
		t.err = err
		return 0, err
	}
	return len(p), nil
}

func sendArm(stream pb.Charly_RunServer, callID string, arm any) error {
	payload, err := json.Marshal(arm)
	if err != nil {
		return status.Errorf(codes.Internal, "encode subcommand:migrate stream arm: %v", err)
	}
	if err := stream.Send(&pb.TerminalFrame{CallId: callID, StreamJson: payload}); err != nil {
		return err
	}
	return nil
}
