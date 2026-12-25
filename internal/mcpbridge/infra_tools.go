package mcpbridge

import (
	"context"
	"errors"

	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (b *Bridge) handleDeployGitStack(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.stacks == nil {
		return nil, errServiceUnavailable
	}
	// Strictly strip any start_command field (including non-string payloads); never forward raw shell hooks.
	rawStartCmd, hasStartCmd := req.Arguments["start_command"]
	startCmdPresent := hasStartCmd && rawStartCmd != nil
	name := argString(req.Arguments, "name")
	stackID := defaultStr(argString(req.Arguments, "stack_id"), argString(req.Arguments, "id"))
	if stackID == "" {
		stackID = slugify(name)
	}
	if stackID == "" || name == "" {
		return nil, errInvalidArgs
	}
	if portPtr, ok := argIntPtr(req.Arguments, "port"); !ok {
		return nil, errInvalidArgs
	} else if portPtr != nil && (*portPtr < 1 || *portPtr > 65535) {
		return nil, errInvalidArgs
	}
	approvalID, ok := argStringStrict(req.Arguments, "approval_id")
	if !ok {
		return nil, errInvalidArgs
	}
	nodeID := defaultStr(argString(req.Arguments, "node_id"), defaultNodeID)
	repoURL := argString(req.Arguments, "repo_url")
	branch := argString(req.Arguments, "branch")
	composePath := argString(req.Arguments, "compose_path")
	filename := argString(req.Arguments, "filename")
	composeText, _ := argRawString(req.Arguments, "compose")

	var (
		rec store.StackDefinitionRecord
		err error
	)
	if existing, getErr := b.stacks.GetStack(ctx, stackID); errors.Is(getErr, store.ErrNotFound) {
		rec, err = b.stacks.CreateStack(ctx, req.Actor, stackssvc.CreateStackInput{
			ID:          stackID,
			ProjectID:   req.ProjectID,
			NodeID:      nodeID,
			Name:        name,
			Filename:    filename,
			RepoURL:     repoURL,
			Branch:      branch,
			ComposePath: composePath,
		})
	} else if getErr == nil {
		if existing.ProjectID != req.ProjectID {
			return nil, errProjectMismatch
		}
		upd := stackssvc.UpdateStackInput{Name: &name}
		if repoURL != "" {
			upd.RepoURL = &repoURL
		}
		if branch != "" {
			upd.Branch = &branch
		}
		if composePath != "" {
			upd.ComposePath = &composePath
		}
		if filename != "" {
			upd.Filename = &filename
		}
		rec, err = b.stacks.UpdateStack(ctx, req.Actor, stackID, upd)
	} else {
		err = getErr
	}
	if err != nil {
		return nil, sanitizeDomainErr(err, errStackFailed)
	}

	out := map[string]any{
		"ok":                     true,
		"stack":                  rec,
		"deployed":               false,
		"start_command_stripped": startCmdPresent,
	}
	if composeText != "" && b.stacks.ModuleAvailable(ctx) && b.stacks.DockerAvailable(ctx, rec.NodeID) {
		depRes, depErr := b.stacks.DeployStack(ctx, stackssvc.DeployStackInput{
			StackID:    rec.ID,
			Actor:      req.Actor,
			ApprovalID: approvalID,
			Compose:    composeText,
		})
		if depErr != nil {
			return nil, sanitizeDomainErr(depErr, errStackFailed)
		}
		out["deployed"] = true
		out["deployment"] = depRes
	}
	return out, nil
}

func (b *Bridge) handleDeleteGitStack(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.stacks == nil {
		return nil, errServiceUnavailable
	}
	stackID := defaultStr(argString(req.Arguments, "stack_id"), argString(req.Arguments, "id"))
	if stackID == "" {
		return nil, errInvalidArgs
	}
	approvalID, ok := argStringStrict(req.Arguments, "approval_id")
	if !ok {
		return nil, errInvalidArgs
	}
	def, err := b.stacks.GetStack(ctx, stackID)
	if err != nil {
		return nil, sanitizeDomainErr(err, errStackFailed)
	}
	if def.ProjectID != req.ProjectID {
		return nil, errProjectMismatch
	}
	if def.CurrentStatus == "deployed" || def.CurrentStatus == "starting" || def.CurrentStatus == "running" || def.CurrentStatus == "degraded" {
		if !(b.stacks.ModuleAvailable(ctx) && b.stacks.DockerAvailable(ctx, def.NodeID)) {
			return nil, errRuntimeUnavailable
		}
		if _, rerr := b.stacks.RemoveStack(ctx, stackID, req.Actor, "", approvalID); rerr != nil {
			return nil, sanitizeDomainErr(rerr, errStackFailed)
		}
	}
	if err := b.stacks.DeleteStack(ctx, req.Actor, stackID); err != nil {
		return nil, sanitizeDomainErr(err, errStackFailed)
	}
	return map[string]any{"ok": true, "deleted": true, "stack_id": stackID}, nil
}

func (b *Bridge) handleDomainTLS(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.edge == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	approvalID, ok := argStringStrict(req.Arguments, "approval_id")
	if !ok {
		return nil, errInvalidArgs
	}
	switch action {
	case "list":
		routes, err := b.edge.ListRoutes(ctx, req.ProjectID, defaultListLimit)
		if err != nil {
			return nil, sanitizeDomainErr(err, errEdgeFailed)
		}
		return map[string]any{"ok": true, "action": "list", "routes": routes}, nil
	case "bind":
		domain := argString(req.Arguments, "domain")
		routeID := defaultStr(argString(req.Arguments, "route_id"), slugify(domain))
		if routeID == "" || domain == "" {
			return nil, errInvalidArgs
		}
		port := 0
		if p, ok := argIntPtr(req.Arguments, "upstream_port"); !ok {
			return nil, errInvalidArgs
		} else if p != nil {
			port = *p
		} else if p2, ok2 := argIntPtr(req.Arguments, "port"); !ok2 {
			return nil, errInvalidArgs
		} else if p2 != nil {
			port = *p2
		}
		strip := false
		sp, ok := argBoolPtrStrict(req.Arguments, "strip_prefix")
		if !ok {
			return nil, errInvalidArgs
		}
		if sp != nil {
			strip = *sp
		}
		rec, err := b.edge.UpsertRoute(ctx, edgesvc.RouteUpsertInput{
			RouteID:         routeID,
			ProjectID:       req.ProjectID,
			NodeID:          defaultStr(argString(req.Arguments, "node_id"), defaultNodeID),
			Domain:          domain,
			PathPrefix:      argString(req.Arguments, "path_prefix"),
			UpstreamService: defaultStr(argString(req.Arguments, "upstream_service"), "app"),
			UpstreamPort:    port,
			TLSMode:         argString(req.Arguments, "tls_mode"),
			StripPrefix:     strip,
			ApprovalID:      approvalID,
			Actor:           req.Actor,
		})
		if err != nil {
			return nil, sanitizeDomainErr(err, errEdgeFailed)
		}
		return map[string]any{"ok": true, "action": "bind", "route": rec}, nil
	case "unbind":
		routeID := defaultStr(argString(req.Arguments, "route_id"), slugify(argString(req.Arguments, "domain")))
		if routeID == "" {
			return nil, errInvalidArgs
		}
		existing, err := b.edge.GetRoute(ctx, routeID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errEdgeFailed)
		}
		if existing.ProjectID != req.ProjectID {
			return nil, errProjectMismatch
		}
		if err := b.edge.DeleteRoute(ctx, routeID, approvalID, req.Actor); err != nil {
			return nil, sanitizeDomainErr(err, errEdgeFailed)
		}
		return map[string]any{"ok": true, "action": "unbind", "deleted": true, "route_id": routeID}, nil
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) handleIntrusionScan(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.security == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	nodeID := defaultStr(argString(req.Arguments, "node_id"), defaultNodeID)
	switch action {
	case "scan":
		var evalResp *securitysvc.EvaluateIntrusionResponse
		if rawEvents, ok := req.Arguments["events"]; ok && rawEvents != nil {
			var evs []securitysvc.IntrusionEventInput
			if err := decodeArgValue(rawEvents, &evs); err != nil {
				return nil, errInvalidArgs
			}
			winS, ok1 := argIntPtr(req.Arguments, "window_seconds")
			burst, ok2 := argIntPtr(req.Arguments, "burst_threshold")
			crit, ok3 := argIntPtr(req.Arguments, "critical_threshold")
			if !ok1 || !ok2 || !ok3 {
				return nil, errInvalidArgs
			}
			in := securitysvc.IntrusionEvalInput{
				ProjectID: req.ProjectID,
				NodeID:    nodeID,
				Events:    evs,
				Actor:     req.Actor,
			}
			if winS != nil {
				in.WindowSeconds = *winS
			}
			if burst != nil {
				in.BurstThreshold = *burst
			}
			if crit != nil {
				in.CriticalThreshold = *crit
			}
			res, err := b.security.EvaluateIntrusion(ctx, in)
			if err != nil {
				return nil, sanitizeDomainErr(err, errSecurityFailed)
			}
			evalResp = &res
		}
		findings, err := b.security.ListFindings(ctx, req.ProjectID, nodeID, "", "", defaultListLimit)
		if err != nil {
			return nil, sanitizeDomainErr(err, errSecurityFailed)
		}
		out := map[string]any{"ok": true, "action": "scan", "findings": findings}
		if evalResp != nil {
			out["evaluation"] = evalResp
		}
		return out, nil
	case "block_ip":
		cidr, ok := argStringStrict(req.Arguments, "cidr_or_ip")
		if !ok {
			return nil, errInvalidArgs
		}
		if cidr == "" {
			cidr, ok = argStringStrict(req.Arguments, "ip")
			if !ok {
				return nil, errInvalidArgs
			}
		}
		if cidr == "" {
			return nil, errInvalidArgs
		}
		approvalID, ok := argStringStrict(req.Arguments, "approval_id")
		if !ok {
			return nil, errInvalidArgs
		}
		entryID := defaultStr(argString(req.Arguments, "entry_id"), "blk-"+slugify(cidr))
		portPtr, ok1 := argIntPtr(req.Arguments, "port")
		sshPtr, ok2 := argIntPtr(req.Arguments, "ssh_port")
		if !ok1 || !ok2 {
			return nil, errInvalidArgs
		}
		in := securitysvc.BlocklistUpsertInput{
			EntryID:    entryID,
			ProjectID:  req.ProjectID,
			NodeID:     nodeID,
			CIDROrIP:   cidr,
			Protocol:   argString(req.Arguments, "protocol"),
			Reason:     argString(req.Arguments, "reason"),
			ApprovalID: approvalID,
			Actor:      req.Actor,
		}
		if portPtr != nil {
			in.Port = *portPtr
		}
		if sshPtr != nil {
			in.SSHPort = *sshPtr
		}
		rec, err := b.security.UpsertBlocklistEntry(ctx, in)
		if err != nil {
			return nil, sanitizeDomainErr(err, errSecurityFailed)
		}
		return map[string]any{"ok": true, "action": "block_ip", "entry": rec}, nil
	default:
		return nil, errUnsupportedAction
	}
}
