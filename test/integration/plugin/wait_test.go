// Copyright 2024 The PipeCD Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package plugin

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/pipe-cd/pipecd/pkg/configv1"
	"github.com/pipe-cd/pipecd/pkg/model"
	pluginapi "github.com/pipe-cd/pipecd/pkg/plugin/api/v1alpha1"
	"github.com/pipe-cd/pipecd/pkg/plugin/api/v1alpha1/common"
	"github.com/pipe-cd/pipecd/pkg/plugin/api/v1alpha1/deployment"
	"github.com/pipe-cd/pipecd/pkg/plugin/pipedservice"
	"github.com/pipe-cd/pipecd/pkg/rpc/rpcclient"
)

type waitPluginService struct {
	pipedservice.UnimplementedPluginServiceServer
	metadata chan *pipedservice.PutStageMetadataRequest
}

func (s *waitPluginService) GetStageMetadata(context.Context, *pipedservice.GetStageMetadataRequest) (*pipedservice.GetStageMetadataResponse, error) {
	return &pipedservice.GetStageMetadataResponse{}, nil
}

func (s *waitPluginService) PutStageMetadata(ctx context.Context, req *pipedservice.PutStageMetadataRequest) (*pipedservice.PutStageMetadataResponse, error) {
	select {
	case s.metadata <- req:
		return &pipedservice.PutStageMetadataResponse{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (*waitPluginService) ReportStageLogs(context.Context, *pipedservice.ReportStageLogsRequest) (*pipedservice.ReportStageLogsResponse, error) {
	return &pipedservice.ReportStageLogsResponse{}, nil
}

func (*waitPluginService) ReportStageLogsFromLastCheckpoint(context.Context, *pipedservice.ReportStageLogsFromLastCheckpointRequest) (*pipedservice.ReportStageLogsFromLastCheckpointResponse, error) {
	return &pipedservice.ReportStageLogsFromLastCheckpointResponse{}, nil
}

func TestWaitPluginProcess(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "wait")
	buildCtx, cancelBuild := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancelBuild()
	output, err := exec.CommandContext(buildCtx, "go", "-C", "../../../pkg/app/pipedv1/plugin/wait", "build", "-o", binary, ".").CombinedOutput()
	require.NoError(t, err, "%s", output)

	pipedListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	pipedServer := grpc.NewServer()
	service := &waitPluginService{metadata: make(chan *pipedservice.PutStageMetadataRequest, 2)}
	pipedservice.RegisterPluginServiceServer(pipedServer, service)
	go func() { _ = pipedServer.Serve(pipedListener) }()
	t.Cleanup(pipedServer.Stop)

	pluginPort, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	pluginAddr := pluginPort.Addr().String()
	port := pluginPort.Addr().(*net.TCPAddr).Port
	require.NoError(t, pluginPort.Close())
	config, err := json.Marshal(config.PipedPlugin{Name: "wait", Port: port, URL: "file://" + binary})
	require.NoError(t, err)

	logFile, err := os.Create(filepath.Join(dir, "wait.log"))
	require.NoError(t, err)
	defer logFile.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "start",
		"--piped-plugin-service", pipedListener.Addr().String(), "--config", string(config))
	cmd.Stdout, cmd.Stderr = logFile, logFile
	require.NoError(t, cmd.Start())
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			logs, _ := os.ReadFile(logFile.Name())
			t.Logf("WAIT plugin output:\n%s", logs)
		}
	}()

	client, err := pluginapi.NewClient(ctx, "wait", pluginAddr, rpcclient.WithInsecure(), rpcclient.WithBlock())
	require.NoError(t, err)
	defer client.Close()

	stages, err := client.FetchDefinedStages(ctx, &deployment.FetchDefinedStagesRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{"WAIT"}, stages.GetStages())

	req := &deployment.ExecuteStageRequest{Input: &deployment.ExecutePluginInput{
		Deployment: &model.Deployment{
			Id: "deployment", ApplicationId: "app", ApplicationName: "app",
			PipedId: "piped", ProjectId: "project",
			GitPath: &model.ApplicationGitPath{Repo: &model.ApplicationGitRepository{Id: "repo"}, Path: "apps/wait"},
			Trigger: &model.DeploymentTrigger{
				Timestamp: 1,
				Commit:    &model.Commit{Hash: "abcdef", Message: "Test WAIT", Author: "test", Branch: "master", CreatedAt: 1},
			},
		},
		Stage: &model.PipelineStage{Id: "invalid-stage", Name: "WAIT", CreatedAt: 1, UpdatedAt: 1},
		TargetDeploymentSource: &common.DeploymentSource{
			ApplicationConfig: []byte("apiVersion: pipecd.dev/v1beta1\nkind: Application\nspec: {}\n"),
		},
		StageConfig: []byte(`{"duration":"0s"}`),
	}}
	response, err := client.ExecuteStage(ctx, req)
	require.NoError(t, err)
	require.Equal(t, model.StageStatus_STAGE_FAILURE, response.GetStatus())

	req.Input.Stage.Id = "valid-stage"
	req.Input.StageConfig = []byte(`{"duration":"1ms"}`)
	response, err = client.ExecuteStage(ctx, req)
	require.NoError(t, err)
	require.Equal(t, model.StageStatus_STAGE_SUCCESS, response.GetStatus())

	select {
	case metadata := <-service.metadata:
		require.Equal(t, "deployment", metadata.GetDeploymentId())
		require.Equal(t, "valid-stage", metadata.GetStageId())
		require.Equal(t, "startTime", metadata.GetKey())
	case <-ctx.Done():
		t.Fatal("WAIT plugin did not save its start time through PluginService")
	}
}
