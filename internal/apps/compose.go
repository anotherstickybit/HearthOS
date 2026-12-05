package apps

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"hearthos/internal/domain"
)

const maxComposeOutput = 16 * 1024

type Compose interface {
	Up(ctx context.Context, project, file string) error
	Down(ctx context.Context, project, file string) error
}

type ExecCompose struct {
	dockerBinary string
}

func NewExecCompose() *ExecCompose {
	return &ExecCompose{dockerBinary: "docker"}
}

func (compose *ExecCompose) Up(ctx context.Context, project, file string) error {
	return compose.run(ctx, project, file, "up", "-d", "--remove-orphans")
}

func (compose *ExecCompose) Down(ctx context.Context, project, file string) error {
	return compose.run(ctx, project, file, "down", "--remove-orphans")
}

func (compose *ExecCompose) run(ctx context.Context, project, file string, arguments ...string) error {
	args := []string{"compose", "-p", project, "-f", file}
	args = append(args, arguments...)
	command := exec.CommandContext(ctx, compose.dockerBinary, args...)
	output := &cappedWriter{limit: maxComposeOutput}
	command.Stdout = output
	command.Stderr = output
	if err := command.Run(); err != nil {
		details := strings.TrimSpace(output.String())
		if details == "" {
			return fmt.Errorf("docker compose %s: %w", arguments[0], err)
		}
		return fmt.Errorf("docker compose %s: %w: %s", arguments[0], err, details)
	}
	return nil
}

type cappedWriter struct {
	buffer bytes.Buffer
	limit  int
}

func (writer *cappedWriter) Write(value []byte) (int, error) {
	remaining := writer.limit - writer.buffer.Len()
	if remaining > 0 {
		if len(value) > remaining {
			writer.buffer.Write(value[:remaining])
		} else {
			writer.buffer.Write(value)
		}
	}
	return len(value), nil
}

func (writer *cappedWriter) String() string {
	return writer.buffer.String()
}

func composeError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("compose operation: %w: %w", err, domain.ErrUnavailable)
}
