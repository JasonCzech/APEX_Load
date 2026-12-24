package generatorrpc

import (
	"context"
	"fmt"
	"strings"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/engine"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// A separate RPC makes traffic-free revalidation safe with older generators:
// an unsupported peer returns Unimplemented instead of interpreting a commit.
const FeaturePreparationReadinessV1 = "prepare_readiness_v1"

// CheckPreparation checks only staged controller-owned state. It must never
// call runtime preflight, initialize protocols or execute user actions. When
// the request asks for it, it also asks the Appium server of every device
// list group whether it answers, which opens no session.
func (s *Service) CheckPreparation(ctx context.Context, req *pb.PreparationCheckRequest) (*pb.WorkCommitAck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ack, deviceGroups, err := s.checkPreparedStage(ctx, req)
	if err != nil {
		return nil, err
	}
	// The stage is renewed and the service lock released: a server that does
	// not answer must not hold up the generator.
	if err := engine.CheckDeviceHubs(ctx, deviceGroups); err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return ack, nil
}

// checkPreparedStage is CheckPreparation's part under the service lock, with
// the groups whose device hubs the request asks to check.
func (s *Service) checkPreparedStage(ctx context.Context, req *pb.PreparationCheckRequest) (*pb.WorkCommitAck, []engine.GroupConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, status.FromContextError(err).Err()
	}
	if req == nil || (len(req.GetRunSupervisionToken()) != 0 && len(req.GetRunSupervisionToken()) != RunSupervisionTokenSize) || strings.TrimSpace(req.TestId) == "" || len(req.TestId) > 512 || len(req.ExpectedGroups) == 0 || len(req.ExpectedGroups) > 1024 {
		return nil, nil, status.Error(codes.InvalidArgument, "test identity and 1-1024 expected groups required")
	}
	for name, count := range req.ExpectedGroups {
		if strings.TrimSpace(name) == "" || count < 0 {
			return nil, nil, status.Error(codes.InvalidArgument, "invalid expected group")
		}
		if err := validateGeneratorFieldBytes(name, "group_name", maxGeneratorGroupNameBytes); err != nil {
			return nil, nil, err
		}
	}
	if len(req.ExpectedRuntimeResources) > len(req.ExpectedGroups) {
		return nil, nil, status.Error(codes.InvalidArgument, "unexpected runtime resource groups")
	}
	for name, claim := range req.ExpectedRuntimeResources {
		count, ok := req.ExpectedGroups[name]
		if !ok || claim == nil {
			return nil, nil, status.Error(codes.InvalidArgument, "invalid expected runtime resource group")
		}
		if err := validateRuntimeResourceClaim(claim, count); err != nil {
			return nil, nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, status.FromContextError(err).Err()
	}
	if s.draining || !s.executionEnabled || s.lifecycleCoordinator.stageTTL <= 0 {
		return nil, nil, status.Error(codes.FailedPrecondition, "generator cannot retain a preparation")
	}
	if err := s.validateMutationGenerationLocked(req.ExecutionGeneration); err != nil {
		return nil, nil, err
	}
	assignment, exists := s.assignments[req.TestId]
	if !exists || assignment.executionGeneration != req.ExecutionGeneration || !assignment.prepareOnly || assignment.committed {
		return nil, nil, status.Error(codes.FailedPrecondition, "prepared assignment no longer available")
	}
	if stopping := s.lifecycleCoordinator.isStoppingLocked(req.TestId); stopping || s.lifecycleCoordinator.pendingStages[req.TestId] != nil || s.lifecycleCoordinator.pendingControls[req.TestId] != nil {
		return nil, nil, status.Error(codes.FailedPrecondition, "prepared assignment is changing")
	}
	// Preparation retains an uncommitted STAGED supervision claim. Reuse the
	// read-only pre-commit validator so identity, expiry and restart fences are
	// checked without arming the claim or crossing the execution boundary.
	if _, err := s.validateRunSupervisionCommitLocked(&pb.WorkCommitRequest{
		TestId: req.TestId, ExecutionGeneration: req.ExecutionGeneration, RunSupervisionToken: req.RunSupervisionToken,
	}, s.nowTime()); err != nil {
		return nil, nil, err
	}
	if assignment.requireTestExecutionLease && !s.testExecutionLeaseCurrentLocked(req.TestId, req.ExecutionGeneration, s.nowTime()) {
		return nil, nil, status.Error(codes.FailedPrecondition, "prepared execution lease expired")
	}
	if assignment.preparationCapacityClaim != nil && !proto.Equal(assignment.preparationCapacityClaim, s.podCapacityClaims[req.TestId]) {
		return nil, nil, status.Error(codes.FailedPrecondition, "prepared peak capacity reservation changed")
	}
	if len(assignment.groups) != len(req.ExpectedGroups) || len(s.executions[req.TestId]) != len(req.ExpectedGroups) {
		return nil, nil, status.Error(codes.FailedPrecondition, "prepared group membership changed")
	}
	if len(req.ExpectedRuntimeResources) != len(assignment.groupRuntimeResourceClaims) {
		return nil, nil, status.Error(codes.FailedPrecondition, "prepared runtime resource membership changed")
	}
	for name, expected := range req.ExpectedRuntimeResources {
		actual := assignment.groupRuntimeResourceClaims[name]
		admission := runtimeResourceAdmission(actual, assignment.groupRuntimeResources[name])
		if !ValidRuntimeResourceAdmission(expected, admission) {
			return nil, nil, status.Error(codes.FailedPrecondition, "prepared runtime resource reservation changed")
		}
	}
	var deviceGroups []engine.GroupConfig
	for name, count := range req.ExpectedGroups {
		actual, ok := assignment.groups[name]
		execution := s.executions[req.TestId][name]
		if !ok || actual != count || execution == nil || execution.started.Load() || execution.executionGeneration != req.ExecutionGeneration {
			return nil, nil, status.Error(codes.FailedPrecondition, "prepared group reservation changed")
		}
		if execution.engine == nil || !execution.engine.RuntimeResourceReservationsCurrent() {
			return nil, nil, status.Error(codes.FailedPrecondition, "prepared engine resource reservation changed")
		}
		select {
		case <-execution.done:
			return nil, nil, status.Error(codes.FailedPrecondition, "prepared execution ended")
		default:
		}
		if req.GetCheckDeviceHubs() && execution.stagedConfig != nil {
			deviceGroups = append(deviceGroups, execution.stagedConfig.Groups...)
		}
	}
	// Refresh only an existing, validated reservation; never resurrect expired
	// stages. The ordinary stage timer still reclaims abandoned preparations.
	if !time.Now().Before(s.lifecycleCoordinator.stageExpiresAt[req.TestId]) {
		return nil, nil, status.Error(codes.FailedPrecondition, "prepared stage deadline expired")
	}
	if req.RenewStaging {
		s.lifecycleCoordinator.scheduleStageExpiryLocked(s, req.TestId)
	}
	return &pb.WorkCommitAck{Accepted: true, RuntimeResourceAdmissions: s.runtimeResourceAdmissionsLocked(assignment)}, deviceGroups, nil
}

func (c *Client) CheckPreparation(ctx context.Context, testID string, generation uint64, groups map[string]int32, token []byte) error {
	_, err := c.CheckPreparationResources(ctx, testID, generation, groups, token, nil)
	return err
}

// CheckPreparationResources retains the old state-only RPC and verifies every
// expected resource admission. An old peer's empty acknowledgement fails closed.
func (c *Client) CheckPreparationResources(ctx context.Context, testID string, generation uint64, groups map[string]int32, token []byte, claims map[string]*pb.RuntimeResourceClaim) (map[string]*pb.RuntimeResourceAdmission, error) {
	return c.checkPreparation(ctx, preparationCheckRequest(testID, generation, groups, token, claims))
}

// CheckPreparationDeviceHubs is CheckPreparationResources that also has the
// generator ask the Appium server of every prepared device list group whether
// it answers. Only a deviceprovider.FeatureDeviceMatrixV1 peer reads that
// part; claims is nil for a run without resource-backed groups.
func (c *Client) CheckPreparationDeviceHubs(ctx context.Context, testID string, generation uint64, groups map[string]int32, token []byte, claims map[string]*pb.RuntimeResourceClaim) (map[string]*pb.RuntimeResourceAdmission, error) {
	request := preparationCheckRequest(testID, generation, groups, token, claims)
	request.CheckDeviceHubs = true
	return c.checkPreparation(ctx, request)
}

func preparationCheckRequest(testID string, generation uint64, groups map[string]int32, token []byte, claims map[string]*pb.RuntimeResourceClaim) *pb.PreparationCheckRequest {
	return &pb.PreparationCheckRequest{TestId: testID, ExecutionGeneration: generation, ExpectedGroups: cloneStringInt32Map(groups), RunSupervisionToken: append([]byte(nil), token...), RenewStaging: true, ExpectedRuntimeResources: CloneRuntimeResourceClaims(claims)}
}

func (c *Client) checkPreparation(ctx context.Context, request *pb.PreparationCheckRequest) (map[string]*pb.RuntimeResourceAdmission, error) {
	claims := request.GetExpectedRuntimeResources()
	ack, err := c.rpc.CheckPreparation(ctx, request)
	if err != nil {
		return nil, err
	}
	if !ack.GetAccepted() {
		return nil, fmt.Errorf("generator rejected preparation readiness: %s", ack.GetErrorMessage())
	}
	admissions := ack.GetRuntimeResourceAdmissions()
	if len(admissions) != len(claims) {
		return nil, fmt.Errorf("runtime resource readiness membership mismatch")
	}
	for name, claim := range claims {
		if !ValidRuntimeResourceAdmission(claim, admissions[name]) {
			return nil, fmt.Errorf("runtime resource readiness admission mismatch")
		}
	}
	return CloneRuntimeResourceAdmissions(admissions), nil
}
