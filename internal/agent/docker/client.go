package docker

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type Client struct {
	cli *client.Client
}

func NewClient() (*Client, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &Client{cli: cli}, nil
}

// NewClientFromDocker wraps an initialized Docker SDK client (useful in tests).
func NewClientFromDocker(cli *client.Client) *Client {
	return &Client{cli: cli}
}

func (c *Client) Close() error {
	if c == nil || c.cli == nil {
		return nil
	}
	return c.cli.Close()
}

// InspectAll lists all containers (running and stopped) and returns a name -> ContainerJSON map.
func (c *Client) InspectAll(ctx context.Context) (map[string]types.ContainerJSON, error) {
	list, err := c.cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	out := make(map[string]types.ContainerJSON, len(list))
	for _, item := range list {
		info, err := c.cli.ContainerInspect(ctx, item.ID)
		if err != nil {
			if client.IsErrNotFound(err) {
				continue
			}
			return nil, fmt.Errorf("inspect container %s: %w", item.ID, err)
		}
		name := strings.TrimPrefix(info.Name, "/")
		if name != "" {
			out[name] = info
		}
	}
	return out, nil
}

func (c *Client) InspectOne(ctx context.Context, name string) (types.ContainerJSON, bool, error) {
	info, err := c.cli.ContainerInspect(ctx, name)
	if err != nil {
		if client.IsErrNotFound(err) {
			return types.ContainerJSON{}, false, nil
		}
		return types.ContainerJSON{}, false, err
	}
	return info, true, nil
}

func (c *Client) ImageExists(ctx context.Context, imageRef string) bool {
	if strings.TrimSpace(imageRef) == "" {
		return false
	}
	_, _, err := c.cli.ImageInspectWithRaw(ctx, imageRef)
	return err == nil
}

func (c *Client) ListImages(ctx context.Context) ([]protocol.DockerImageInfo, error) {
	imgs, err := c.cli.ImageList(ctx, image.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]protocol.DockerImageInfo, 0, len(imgs))
	for _, img := range imgs {
		tags := img.RepoTags
		if tags == nil {
			tags = []string{}
		}
		out = append(out, protocol.DockerImageInfo{
			ID:        img.ID,
			RepoTags:  tags,
			SizeBytes: img.Size,
			CreatedAt: time.Unix(img.Created, 0).UTC(),
		})
	}
	return out, nil
}

// StreamLogs streams container logs line by line, handling both TTY and multiplexed non-TTY containers.
// It enables Docker timestamps and passes each line's original RFC3339Nano timestamp (or empty string if absent).
func (c *Client) StreamLogs(
	ctx context.Context,
	containerName string,
	tail string,
	follow bool,
	onLine func(stream, ts, line string),
) error {
	info, err := c.cli.ContainerInspect(ctx, containerName)
	if err != nil {
		return err
	}
	if tail == "" {
		tail = "200"
	}
	reader, err := c.cli.ContainerLogs(ctx, containerName, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     follow,
		Tail:       tail,
		Timestamps: true,
	})
	if err != nil {
		return err
	}
	defer reader.Close()

	if info.Config != nil && info.Config.Tty {
		return scanLines(reader, "stdout", onLine)
	}

	outR, outW := io.Pipe()
	errR, errW := io.Pipe()

	copyDone := make(chan error, 1)
	go func() {
		_, copyErr := stdcopy.StdCopy(outW, errW, reader)
		_ = outW.Close()
		_ = errW.Close()
		copyDone <- copyErr
	}()

	scanDone := make(chan struct{}, 2)
	go func() {
		_ = scanLines(outR, "stdout", onLine)
		scanDone <- struct{}{}
	}()
	go func() {
		_ = scanLines(errR, "stderr", onLine)
		scanDone <- struct{}{}
	}()

	<-scanDone
	<-scanDone
	copyErr := <-copyDone
	if ctx.Err() != nil {
		return nil
	}
	return copyErr
}

func scanLines(r io.Reader, stream string, onLine func(stream, ts, line string)) error {
	sc := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 1024*1024)
	for sc.Scan() {
		ts, line := splitDockerLogTimestamp(sc.Text())
		onLine(stream, ts, line)
	}
	return sc.Err()
}

func splitDockerLogTimestamp(raw string) (string, string) {
	prefix, rest, hasSpace := strings.Cut(raw, " ")
	if _, err := time.Parse(time.RFC3339Nano, prefix); err == nil {
		if hasSpace {
			return prefix, rest
		}
		return prefix, ""
	}
	return "", raw
}

func ContainerSummary(name, role, composeService string, info *types.ContainerJSON) protocol.ContainerState {
	cs := protocol.ContainerState{
		Name:           name,
		Role:           role,
		ComposeService: composeService,
		Status:         "not-created",
		Health:         "-",
		Uptime:         "-",
	}
	if info == nil {
		return cs
	}
	if info.Config != nil {
		cs.Image = info.Config.Image
		if info.Config.Labels != nil && info.Config.Labels["alcorops.managed"] == "true" {
			cs.Managed = true
		}
	}
	if info.State != nil {
		cs.Status = info.State.Status
		cs.StartedAt = info.State.StartedAt
		cs.ExitCode = info.State.ExitCode
		cs.OOMKilled = info.State.OOMKilled
		if info.State.Health != nil {
			cs.Health = info.State.Health.Status
			if n := len(info.State.Health.Log); n > 0 {
				cs.LastHealthLog = strings.TrimSpace(info.State.Health.Log[n-1].Output)
			}
		}
		if cs.Status == "running" && cs.StartedAt != "" && !strings.HasPrefix(cs.StartedAt, "0001-") {
			cs.Uptime = FormatUptime(cs.StartedAt)
		}
	}
	return cs
}

func FormatUptime(iso string) string {
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		t, err = time.Parse(time.RFC3339, iso)
		if err != nil {
			return "-"
		}
	}
	secs := int(time.Since(t).Seconds())
	if secs < 0 {
		secs = 0
	}
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	hours := mins / 60
	if hours < 24 {
		return fmt.Sprintf("%dh%dm", hours, mins%60)
	}
	days := hours / 24
	return fmt.Sprintf("%dd%dh", days, hours%24)
}

func ContainerEnvMap(info types.ContainerJSON) map[string]string {
	out := make(map[string]string)
	if info.Config == nil {
		return out
	}
	for _, entry := range info.Config.Env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[k] = v
		}
	}
	return out
}

func ContainerDevices(info types.ContainerJSON) []int {
	if info.Config == nil {
		return nil
	}
	raw := ""
	if info.Config.Labels != nil {
		raw = info.Config.Labels["alcorops.devices"]
		if raw == "" {
			raw = info.Config.Labels["deployment.physical-hcu"]
		}
	}
	if raw == "" {
		env := ContainerEnvMap(info)
		for _, k := range []string{
			"HIP_VISIBLE_DEVICES",
			"CARDS",
			"CUDA_VISIBLE_DEVICES",
			"NVIDIA_VISIBLE_DEVICES",
			"ASCEND_RT_VISIBLE_DEVICES",
			"MLU_VISIBLE_DEVICES",
			"ROCR_VISIBLE_DEVICES",
			"MUSA_VISIBLE_DEVICES",
		} {
			if v := env[k]; v != "" && v != "all" && v != "none" {
				raw = v
				break
			}
		}
	}
	return manifest.ParseDeviceList(raw)
}
