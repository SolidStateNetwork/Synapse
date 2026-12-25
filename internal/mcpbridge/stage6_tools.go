package mcpbridge

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
)

func (b *Bridge) handleBlueprint(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.stage6 == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	nodeID := defaultStr(argString(req.Arguments, "node_id"), defaultNodeID)
	approvalID, ok := argStringStrict(req.Arguments, "approval_id")
	if !ok {
		return nil, errInvalidArgs
	}
	switch action {
	case "list":
		catalog := b.stage6.ListBlueprintCatalog()
		deps, err := b.stage6.ListBlueprintDeployments(ctx, req.ProjectID, "", defaultListLimit)
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "list", "catalog": catalog, "deployments": deps}, nil
	case "deploy":
		bpID := argString(req.Arguments, "blueprint_id")
		if bpID == "" {
			return nil, errInvalidArgs
		}
		port := 0
		if p, ok := argIntPtr(req.Arguments, "port"); !ok {
			return nil, errInvalidArgs
		} else if p != nil {
			port = *p
		}
		view, err := b.stage6.DeployBlueprint(ctx, req.Actor, stage6svc.BlueprintDeployInput{
			ProjectID:   req.ProjectID,
			NodeID:      nodeID,
			BlueprintID: bpID,
			Port:        port,
			BindAddress: argString(req.Arguments, "bind_address"),
			CORSPolicy:  argString(req.Arguments, "cors_policy"),
			ApprovalID:  approvalID,
		})
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "deploy", "deployment": view}, nil
	case "undeploy":
		bpID := argString(req.Arguments, "blueprint_id")
		if bpID == "" {
			return nil, errInvalidArgs
		}
		view, err := b.stage6.UndeployBlueprint(ctx, req.Actor, req.ProjectID, nodeID, bpID, approvalID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "undeploy", "deployment": view}, nil
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) handlePlaybooks(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.stage6 == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	switch action {
	case "list":
		pbs, err := b.stage6.ListPlaybooks(ctx, req.ProjectID, defaultListLimit)
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		carts, err := b.stage6.ListCartridges(ctx, req.ProjectID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "list", "playbooks": pbs, "cartridges": carts}, nil
	case "upsert":
		pbID := defaultStr(argString(req.Arguments, "id"), argString(req.Arguments, "playbook_id"))
		name := argString(req.Arguments, "name")
		if pbID == "" || name == "" {
			return nil, errInvalidArgs
		}
		var steps []stage6svc.PlaybookStep
		if err := decodeArgValue(req.Arguments["steps"], &steps); err != nil {
			return nil, errInvalidArgs
		}
		enabled := true
		ep, ok := argBoolPtrStrict(req.Arguments, "enabled")
		if !ok {
			return nil, errInvalidArgs
		}
		if ep != nil {
			enabled = *ep
		}
		pb, err := b.stage6.SavePlaybook(ctx, req.Actor, stage6svc.PlaybookInput{
			ID:        pbID,
			ProjectID: req.ProjectID,
			Name:      name,
			CronExpr:  argString(req.Arguments, "cron_expr"),
			Enabled:   enabled,
			Steps:     steps,
		})
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "upsert", "playbook": pb}, nil
	case "delete":
		pbID := defaultStr(argString(req.Arguments, "id"), argString(req.Arguments, "playbook_id"))
		if pbID == "" {
			return nil, errInvalidArgs
		}
		existing, err := b.stage6.GetPlaybook(ctx, pbID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		if existing.ProjectID != req.ProjectID {
			return nil, errProjectMismatch
		}
		if err := b.stage6.DeletePlaybook(ctx, req.Actor, pbID); err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "delete", "deleted": true, "id": pbID}, nil
	case "run_dag":
		pbID := defaultStr(argString(req.Arguments, "id"), argString(req.Arguments, "playbook_id"))
		if pbID == "" {
			return nil, errInvalidArgs
		}
		existing, err := b.stage6.GetPlaybook(ctx, pbID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		if existing.ProjectID != req.ProjectID {
			return nil, errProjectMismatch
		}
		run, err := b.stage6.RunPlaybook(ctx, req.Actor, pbID, "mcp")
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "run_dag", "run": run}, nil
	case "create_custom_cartridge":
		cid := defaultStr(argString(req.Arguments, "cartridge_id"), argString(req.Arguments, "id"))
		content, ok := argRawString(req.Arguments, "content")
		if cid == "" || !ok {
			return nil, errInvalidArgs
		}
		info, err := b.stage6.CreateCustomCartridge(ctx, req.Actor, stage6svc.CustomCartridgeInput{ID: cid, Content: content})
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "create_custom_cartridge", "cartridge": info}, nil
	case "delete_custom_cartridge":
		cid := defaultStr(argString(req.Arguments, "cartridge_id"), argString(req.Arguments, "id"))
		if cid == "" {
			return nil, errInvalidArgs
		}
		if err := b.stage6.DeleteCustomCartridge(ctx, req.Actor, cid); err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "delete_custom_cartridge", "deleted": true, "cartridge_id": cid}, nil
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) handleTopologyBundle(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.deploy == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	switch action {
	case "export":
		bundle := deploysvc.TopologyBundle{
			SchemaVersion:    deploysvc.DefaultTopologySchema,
			ProjectID:        req.ProjectID,
			Services:         []deploysvc.TopologyService{},
			ActiveCartridges: []string{},
			Routes:           []deploysvc.TopologyRoute{},
		}
		if b.stacks != nil {
			stks, err := b.stacks.ListStacks(ctx, req.ProjectID, "", defaultListLimit)
			if err != nil {
				return nil, sanitizeDomainErr(err, errStackFailed)
			}
			for _, st := range stks {
				bundle.Services = append(bundle.Services, deploysvc.TopologyService{ServiceID: st.ID, Name: st.Name})
			}
		}
		if b.stage6 != nil {
			carts, err := b.stage6.ListCartridges(ctx, req.ProjectID)
			if err != nil {
				return nil, sanitizeDomainErr(err, errStage6Failed)
			}
			for _, c := range carts {
				if c.Active {
					bundle.ActiveCartridges = append(bundle.ActiveCartridges, c.ID)
				}
			}
		}
		if b.edge != nil {
			routes, err := b.edge.ListRoutes(ctx, req.ProjectID, defaultListLimit)
			if err != nil {
				return nil, sanitizeDomainErr(err, errEdgeFailed)
			}
			for _, r := range routes {
				path := r.PathPrefix
				if !strings.HasPrefix(path, "/") {
					path = "/" + path
				}
				bundle.Routes = append(bundle.Routes, deploysvc.TopologyRoute{
					RouteID:   r.ID,
					ServiceID: defaultStr(slugify(r.UpstreamService), r.ID),
					Path:      path,
				})
			}
		}
		signed, err := b.deploy.SignTopologyBundle(ctx, req.ProjectID, bundle)
		if err != nil {
			return nil, sanitizeDomainErr(err, errDeployFailed)
		}
		out := map[string]any{"ok": true, "action": "export", "bundle": signed}
		if b.stage6 != nil {
			docs, derr := b.stage6.GetLexiconDocs(ctx, req.ProjectID)
			if derr != nil {
				return nil, sanitizeDomainErr(derr, errStage6Failed)
			}
			out["lexicon_docs"] = docs
		}
		pipes, perr := b.deploy.ListPipelines(ctx, req.ProjectID, "", defaultListLimit)
		if perr != nil {
			return nil, sanitizeDomainErr(perr, errDeployFailed)
		}
		out["pipelines"] = pipes
		return out, nil
	case "import":
		var incoming deploysvc.TopologyBundle
		if err := decodeArgValue(req.Arguments["bundle"], &incoming); err != nil {
			return nil, errInvalidArgs
		}
		if rawDocs, ok := req.Arguments["lexicon_docs"]; ok && rawDocs != nil {
			return nil, errUnsignedSidePayload
		}
		if rawCarts, ok := req.Arguments["custom_cartridges"]; ok && rawCarts != nil {
			return nil, errUnsignedSidePayload
		}
		gotSigBytes, hexErr := hex.DecodeString(strings.TrimSpace(incoming.BundleSignature))
		if hexErr != nil || len(gotSigBytes) == 0 {
			return nil, errInvalidSignature
		}
		expected, signErr := b.deploy.SignTopologyBundle(ctx, req.ProjectID, deploysvc.TopologyBundle{
			SchemaVersion:    incoming.SchemaVersion,
			ProjectID:        incoming.ProjectID,
			Services:         incoming.Services,
			ActiveCartridges: incoming.ActiveCartridges,
			Routes:           incoming.Routes,
		})
		if signErr != nil {
			return nil, sanitizeDomainErr(signErr, errInvalidSignature)
		}
		expSigBytes, expHexErr := hex.DecodeString(strings.TrimSpace(expected.BundleSignature))
		if expHexErr != nil || len(expSigBytes) == 0 || subtle.ConstantTimeCompare(gotSigBytes, expSigBytes) != 1 {
			return nil, errInvalidSignature
		}
		gotFP := strings.ToLower(strings.TrimSpace(incoming.SignerFingerprint))
		expFP := strings.ToLower(strings.TrimSpace(expected.SignerFingerprint))
		if expFP != "" && subtle.ConstantTimeCompare([]byte(gotFP), []byte(expFP)) != 1 {
			return nil, errInvalidSignature
		}
		out := map[string]any{
			"ok":                        true,
			"action":                    "import",
			"bundle_signature_verified": true,
			"signature_verified":        true,
		}
		if b.deploy.ModuleAvailable(ctx) {
			drift, err := b.deploy.VerifyTopologyDrift(ctx, req.ProjectID, deploysvc.VerifyTopologyDriftInput{
				DesiredBundle: incoming,
			})
			if err != nil {
				return nil, sanitizeDomainErr(err, errInvalidSignature)
			}
			out["drift"] = drift
		}
		return out, nil
	default:
		return nil, errUnsupportedAction
	}
}
