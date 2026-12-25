import json
from pathlib import Path

import httpx
import pytest

from apexload_mcp.client import APEXLoadClient, APEXLoadClientConfig
from apexload_mcp.tools import ENDPOINT_TOOLS, EndpointTool, local_api_guide_text, run_endpoint_tool, run_file_import_tool


def tool(name: str) -> EndpointTool:
    return next(spec for spec in ENDPOINT_TOOLS if spec.name == name)


@pytest.mark.asyncio
async def test_mutating_tool_requires_confirmation():
    result = json.loads(await run_endpoint_tool(tool("run_start"), path_params={"id": "run-1"}))

    assert result["ok"] is False
    assert result["error"]["code"] == "confirmation_required"


@pytest.mark.asyncio
async def test_destructive_tool_requires_reason_after_confirmation():
    result = json.loads(await run_endpoint_tool(tool("script_delete"), path_params={"id": "script-1"}, confirm=True))

    assert result["ok"] is False
    assert result["error"]["code"] == "reason_required"


@pytest.mark.asyncio
async def test_correlation_apply_requires_confirmation():
    result = json.loads(await run_endpoint_tool(
        tool("script_authoring_correlation_preview"),
        path_params={"id": "session-1"},
        payload={"apply": True},
    ))

    assert result["ok"] is False
    assert result["error"]["code"] == "confirmation_required"


@pytest.mark.asyncio
async def test_endpoint_tool_applies_path_params_and_default_project():
    requests: list[httpx.Request] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return httpx.Response(200, json={"ok": True})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1", default_project_id="project-1"),
        transport=httpx.MockTransport(handler),
    )

    result = json.loads(await run_endpoint_tool(tool("script_list"), client=client))

    assert result["ok"] is True
    assert str(requests[0].url) == "http://storm.test/api/v1/scripts?project_id=project-1"


@pytest.mark.asyncio
async def test_endpoint_tool_reports_missing_path_params():
    result = json.loads(await run_endpoint_tool(tool("run_get")))

    assert result["ok"] is False
    assert result["error"]["code"] == "missing_path_params"


@pytest.mark.asyncio
@pytest.mark.parametrize("kind", ["script", "scenario"])
async def test_authoring_read_and_conditional_save_preserve_the_observed_revision(kind):
    tag = f'"{kind}-authoring-v1:revision-1"'
    calls = []

    async def handler(request: httpx.Request) -> httpx.Response:
        calls.append(request)
        if request.method == "GET":
            assert request.url.params["view"] == "authoring"
            return httpx.Response(200, json={"id": "one"}, headers={"ETag": tag})
        if "If-Match" not in request.headers:
            return httpx.Response(428, json={"error": "conditional save required"})
        if request.headers.get("If-Match") != tag:
            return httpx.Response(412, json={"error": "changed"})
        assert request.headers["X-APEXLoad-API-Key"] == "key"
        return httpx.Response(200, json={"id": "one"}, headers={"ETag": '"revision-2"'})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1", api_key="key"), transport=httpx.MockTransport(handler))
    read = json.loads(await run_endpoint_tool(tool(f"{kind}_get"), path_params={"id": "one"}, query={"view": "authoring"}, client=client))
    assert read["etag"] == tag
    saved = json.loads(await run_endpoint_tool(tool(f"{kind}_update"), path_params={"id": "one"}, payload={"name": "edited"}, if_match=read["etag"], confirm=True, client=client))
    assert saved["ok"] and saved["etag"] == '"revision-2"'
    missing = json.loads(await run_endpoint_tool(tool(f"{kind}_update"), path_params={"id": "one"}, payload={"name": "edited"}, confirm=True, client=client))
    assert missing["status_code"] == 428
    failed = json.loads(await run_endpoint_tool(tool(f"{kind}_update"), path_params={"id": "one"}, payload={"name": "edited"}, if_match='"stale"', confirm=True, client=client))
    assert failed["status_code"] == 412
    assert len(calls) == 4  # Never reload or retry a stale save automatically.


@pytest.mark.asyncio
async def test_registered_tool_exposes_if_match(monkeypatch):
    from apexload_mcp import tools
    seen = []

    async def handler(request):
        seen.append(request.headers.get("If-Match"))
        return httpx.Response(200, json={"id": "one"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    monkeypatch.setattr(tools, "APEXLoadClient", lambda: client)

    class Registry:
        def __init__(self):
            self.handlers = {}

        def tool(self, *, name, description):
            def register(handler):
                self.handlers[name] = handler
                return handler
            return register

    registry = Registry()
    tools.register_endpoint_tools(registry)
    await registry.handlers["script_update"](path_params={"id": "one"}, payload={}, if_match='"observed"', confirm=True)
    assert seen == ['"observed"']


@pytest.mark.asyncio
async def test_representative_domain_tools_call_expected_routes():
    seen: list[tuple[str, str]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path))
        return httpx.Response(200, json={"path": request.url.path})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1"),
        transport=httpx.MockTransport(handler),
    )

    calls = [
        (tool("system_parity_status"), {}),
        (tool("auth_effective_access"), {"query": {"project_id": "p1"}}),
        (tool("project_get"), {"path_params": {"id": "p1"}}),
        (tool("script_validate_draft"), {"payload": {"name": "draft"}}),
        (tool("scenario_validate_load_model"), {"payload": {"name": "scenario"}}),
        (tool("run_archive_report"), {"path_params": {"id": "run-1"}}),
        (tool("report_profiles"), {}),
        (tool("ai_policy"), {"query": {"project_id": "p1"}}),
    ]

    for spec, kwargs in calls:
        result = json.loads(await run_endpoint_tool(spec, client=client, **kwargs))
        assert result["ok"] is True

    assert seen == [
        ("GET", "/api/v1/system/parity-status"),
        ("GET", "/api/v1/auth/effective-access"),
        ("GET", "/api/v1/projects/p1"),
        ("POST", "/api/v1/scripts/validate"),
        ("POST", "/api/v1/scenarios/validate-load-model"),
        ("GET", "/api/v1/tests/run-1/archive/report"),
        ("GET", "/api/v1/reports/profiles"),
        ("GET", "/api/v1/ai/policy"),
    ]


@pytest.mark.asyncio
async def test_file_import_requires_confirmation(tmp_path: Path):
    archive = tmp_path / "script.zip"
    archive.write_bytes(b"zip")

    result = json.loads(await run_file_import_tool("enterprise_script_archive", str(archive)))

    assert result["ok"] is False
    assert result["error"]["code"] == "confirmation_required"


@pytest.mark.asyncio
async def test_file_import_posts_accessible_file(tmp_path: Path):
    archive = tmp_path / "script.zip"
    archive.write_bytes(b"zip")
    seen: list[httpx.Request] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        body = await request.aread()
        assert b'name="file"' in body
        assert b"script.zip" in body
        assert b'name="project_id"' in body
        return httpx.Response(200, json={"imported": True})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1", default_project_id="project-1"),
        transport=httpx.MockTransport(handler),
    )

    result = json.loads(await run_file_import_tool("enterprise_script_archive", str(archive), confirm=True, client=client))

    assert result["ok"] is True
    assert seen[0].url.path == "/api/v1/scripts/import/enterprise-script-archive"


def test_api_guide_resource_uses_repo_documentation():
    text = local_api_guide_text()

    assert "APEX Load API User Guide" in text
    assert "MCP" in text or "Service-account" in text

@pytest.mark.parametrize("name,path", [
    ("script_archive", "/scripts/script-1/archive"),
    ("script_restore", "/scripts/script-1/restore"),
    ("scenario_archive", "/scenarios/script-1/archive"),
    ("scenario_restore", "/scenarios/script-1/restore"),
])
@pytest.mark.asyncio
async def test_object_archive_tools_forward_optimistic_version(name, path):
    async def handler(request: httpx.Request) -> httpx.Response:
        assert request.method == "POST"
        assert request.url.path == "/api/v1" + path
        assert json.loads(request.content) == {"updated_at": "2026-10-02T00:00:00Z"}
        return httpx.Response(200, json={"id": "script-1"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    result = json.loads(await run_endpoint_tool(tool(name), path_params={"id": "script-1"}, payload={"updated_at": "2026-10-02T00:00:00Z"}, confirm=True, client=client))
    assert result["ok"] is True

@pytest.mark.asyncio
async def test_project_activity_tool_forwards_resource_filters():
    async def handler(request: httpx.Request) -> httpx.Response:
        assert request.url.path == "/api/v1/projects/project-1/activity"
        assert request.url.params["resource_type"] == "script"
        assert request.url.params["offset"] == "25"
        return httpx.Response(200, json={"events": []})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    result = json.loads(await run_endpoint_tool(tool("project_activity"), path_params={"id": "project-1"}, query={"resource_type": "script", "offset": 25}, client=client))
    assert result["ok"] is True


def test_retired_integrations_are_not_registered():
    assert not any(spec.name.startswith("appdynamics_") for spec in ENDPOINT_TOOLS)
    assert not any("bruno-projection" in spec.path or "bruno-sync" in spec.path for spec in ENDPOINT_TOOLS)


@pytest.mark.asyncio
async def test_supported_source_and_test_selection_parity():
    seen: list[httpx.Request] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        return httpx.Response(200, json={"accepted": True})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    source = {"id": "project", "source_id": "source"}
    result = json.loads(await run_endpoint_tool(tool("monitor_source_update"), path_params=source, payload={"revision": 3, "connection_id": "connection", "dynatrace": {"entities": ["SERVICE-42"]}}, confirm=True, client=client))
    assert result["ok"] is True
    assert seen[-1].method == "PUT"
    assert seen[-1].url.path == "/api/v1/projects/project/monitor-sources/source"
    assert json.loads(seen[-1].content)["revision"] == 3
    await run_endpoint_tool(tool("monitor_source_delete"), path_params=source, query={"revision": 4}, confirm=True, reason="Retire source", client=client)
    assert seen[-1].method == "DELETE"
    assert seen[-1].url.params["revision"] == "4"
    payload = {"project_id": "project", "monitor_bindings": [], "goal_config": {"monitor_rules": []}}
    await run_endpoint_tool(tool("run_create"), payload=payload, confirm=True, client=client)
    assert json.loads(seen[-1].content)["monitor_bindings"] == []
    assert json.loads(seen[-1].content)["goal_config"]["monitor_rules"] == []
    await run_endpoint_tool(tool("run_monitor_series"), path_params={"id": "run"}, query={"source_id": "source", "metric": "calls", "after_key": "cursor"}, client=client)
    assert seen[-1].url.params["after_key"] == "cursor"


@pytest.mark.asyncio
async def test_dynatrace_native_operations_revision_and_evidence_parity():
    seen: list[httpx.Request] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        return httpx.Response(202 if request.method == "POST" else 200, json={"id": "op", "status": "pending"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    params = {"id": "project", "connection_id": "connection"}
    payload = {"kind": "discover", "options": {"kind": "entities", "selector": "type(SERVICE)", "limit": 100}}
    guarded = json.loads(await run_endpoint_tool(tool("dynatrace_operation_create"), path_params=params, payload=payload, client=client))
    assert guarded["error"]["code"] == "confirmation_required"
    assert seen == []
    result = json.loads(await run_endpoint_tool(tool("dynatrace_operation_create"), path_params=params, payload=payload, confirm=True, client=client))
    assert result["ok"] is True
    assert seen[-1].url.path == "/api/v1/projects/project/monitoring/dynatrace-connections/connection/operations"
    assert json.loads(seen[-1].content) == payload
    approved_preview = {"kind": "preview", "source_id": "approved-source"}
    await run_endpoint_tool(tool("dynatrace_operation_create"), path_params=params, payload=approved_preview, confirm=True, client=client)
    assert json.loads(seen[-1].content) == approved_preview
    await run_endpoint_tool(tool("dynatrace_operation_get"), path_params={**params, "operation_id": "op"}, client=client)
    assert seen[-1].url.path.endswith("/operations/op")
    await run_endpoint_tool(tool("dynatrace_connection_delete"), path_params=params, query={"expected_revision": 3}, confirm=True, reason="Retire approved connection", client=client)
    assert seen[-1].url.params["expected_revision"] == "3"
    selection = {"project_id": "project", "metrics": [], "problems": True, "grail": []}
    await run_endpoint_tool(tool("monitor_source_create"), path_params={"id": "project"}, payload={"pack": "dynatrace", "connection_id": "connection", "executor_mode": "collector", "dynatrace": selection}, confirm=True, client=client)
    assert json.loads(seen[-1].content)["dynatrace"] == selection
    await run_endpoint_tool(tool("run_monitor_evidence"), path_params={"id": "run"}, query={"kind": "span", "after_key": "page"}, client=client)
    assert seen[-1].url.params["kind"] == "span"
    assert "target or alert" in tool("run_monitor_evidence").description
    assert "problem, span and trace" in tool("run_monitor_evidence").description


@pytest.mark.asyncio
async def test_rca_v2_tools_call_expected_routes():
    seen: list[tuple[str, str, bytes]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.content))
        return httpx.Response(202, json={"analysis_id": "a1", "state": "queued"})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1"),
        transport=httpx.MockTransport(handler),
    )
    unconfirmed = json.loads(await run_endpoint_tool(tool("run_rca_analyze"), client=client, path_params={"id": "run-1"}, payload={"enrich": True}))
    assert unconfirmed["ok"] is False and seen == []

    calls = [
        (tool("run_rca_analyze"), {"path_params": {"id": "run-1"}, "payload": {"enrich": True}, "confirm": True}),
        (tool("run_rca_status"), {"path_params": {"id": "run-1", "analysis_id": "a1"}}),
        (tool("run_rca_assessment"), {"path_params": {"id": "run-1"}}),
        (tool("run_rca_bundle"), {"path_params": {"id": "run-1", "analysis_id": "a1"}}),
        (tool("run_rca_check_narration"), {"path_params": {"id": "run-1", "analysis_id": "a1"}, "payload": {"narrative": "anomaly-0000000000000001 rose"}}),
        (tool("run_rca_critiques"), {"path_params": {"id": "run-1", "analysis_id": "a1"}}),
        (tool("run_rca_critique_add"), {"path_params": {"id": "run-1", "analysis_id": "a1"}, "payload": {"narrative": "grounded"}, "confirm": True}),
        (tool("run_rca_write_up"), {"path_params": {"id": "run-1", "analysis_id": "a1"}, "confirm": True}),
    ]
    for spec, kwargs in calls:
        result = json.loads(await run_endpoint_tool(spec, client=client, **kwargs))
        assert result["ok"] is True

    assert [(method, path) for method, path, _ in seen] == [
        ("POST", "/api/v1/tests/run-1/archive/root-cause/analyses"),
        ("GET", "/api/v1/tests/run-1/archive/root-cause/analyses/a1"),
        ("GET", "/api/v1/tests/run-1/archive/root-cause/v2"),
        ("GET", "/api/v1/tests/run-1/archive/root-cause/analyses/a1/bundle"),
        ("POST", "/api/v1/tests/run-1/archive/root-cause/analyses/a1/narration-check"),
        ("GET", "/api/v1/tests/run-1/archive/root-cause/analyses/a1/critiques"),
        ("POST", "/api/v1/tests/run-1/archive/root-cause/analyses/a1/critiques"),
        ("POST", "/api/v1/tests/run-1/archive/root-cause/analyses/a1/narrative"),
    ]
    assert json.loads(seen[0][2]) == {"enrich": True}


@pytest.mark.asyncio
async def test_elastic_connection_and_inspection_parity():
    seen: list[tuple[str, str, dict]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        payload = json.loads(request.content) if request.content else {}
        seen.append((request.method, request.url.path, payload))
        return httpx.Response(200, json={"id": "op", "status": "complete"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    params = {"id": "p", "connection_id": "c", "operation_id": "op"}
    guarded = json.loads(await run_endpoint_tool(tool("elastic_inspection_create"), path_params=params, payload={"kind": "verify", "expected_revision": 2}, client=client))
    assert guarded["error"]["code"] == "confirmation_required"
    for name, kwargs in [
        ("elastic_connection_list", {}),
        ("elastic_inspection_create", {"payload": {"kind": "verify", "expected_revision": 2}, "confirm": True}),
        ("elastic_inspection_get", {}),
        ("elastic_inspection_cancel", {"confirm": True, "reason": "Cancel pending discovery"}),
    ]:
        result = json.loads(await run_endpoint_tool(tool(name), path_params=params, client=client, **kwargs))
        assert result["ok"] is True
    assert seen == [
        ("GET", "/api/v1/projects/p/monitoring/elk-connections", {}),
        ("POST", "/api/v1/projects/p/monitoring/elk-connections/c/inspections", {"kind": "verify", "expected_revision": 2}),
        ("GET", "/api/v1/projects/p/monitoring/elk-connections/c/inspections/op", {}),
        ("DELETE", "/api/v1/projects/p/monitoring/elk-connections/c/inspections/op", {}),
    ]


@pytest.mark.asyncio
async def test_elastic_evidence_projection_filter_parity():
    seen: list[httpx.Request] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        return httpx.Response(200, json={"evidence": [], "has_more": False})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    filters = {"kind": "span", "source_id": "elastic-source", "service": "checkout", "severity": "error", "trace_id": "trace+id", "from": "2026-10-06T10:00:00Z", "until": "2026-10-06T10:01:00Z", "limit": 100, "after_key": "cursor"}
    result = json.loads(await run_endpoint_tool(tool("run_monitor_evidence"), path_params={"id": "run"}, query=filters, client=client))
    assert result["ok"] is True
    assert dict(seen[-1].url.params) == {key: str(value) for key, value in filters.items()}
    assert "UTC from/until" in tool("run_monitor_evidence").description


@pytest.mark.asyncio
async def test_browser_intelligence_tools_call_expected_routes():
    seen: list[tuple[str, str, str]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.url.query.decode()))
        return httpx.Response(200, json={"ok": True})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1", default_project_id="p1"),
        transport=httpx.MockTransport(handler),
    )
    unconfirmed = json.loads(await run_endpoint_tool(tool("analysis_policy_update"), client=client, path_params={"id": "policy-1"}, payload={"revision": 3}))
    assert unconfirmed["ok"] is False and seen == []

    calls = [
        (tool("run_archive_browser_findings"), {"path_params": {"id": "run-1"}}),
        (tool("run_archive_browser_interactions"), {"path_params": {"id": "run-1"}}),
        (tool("run_archive_journeys"), {"path_params": {"id": "run-1"}}),
        (tool("run_archive_browser_har_entry"), {"path_params": {"id": "run-1"}, "query": {"request_id": "gen-request-7"}}),
        (tool("analysis_policy_list"), {"query": {"kind": "browser_policy"}}),
        (tool("analysis_policy_get"), {"path_params": {"id": "policy-1"}, "query": {"revision": 2}}),
        (tool("analysis_policy_update"), {"path_params": {"id": "policy-1"}, "payload": {"kind": "browser_policy", "name": "Vitals", "definition": {}, "revision": 3}, "confirm": True}),
    ]
    for spec, kwargs in calls:
        result = json.loads(await run_endpoint_tool(spec, client=client, **kwargs))
        assert result["ok"] is True

    assert [(method, path) for method, path, _ in seen] == [
        ("GET", "/api/v1/tests/run-1/archive/browser-findings"),
        ("GET", "/api/v1/tests/run-1/archive/browser-interactions"),
        ("GET", "/api/v1/tests/run-1/archive/journeys"),
        ("GET", "/api/v1/tests/run-1/archive/browser/har-entry"),
        ("GET", "/api/v1/analysis/policies"),
        ("GET", "/api/v1/analysis/policies/policy-1"),
        ("PUT", "/api/v1/analysis/policies/policy-1"),
    ]
    assert "request_id=gen-request-7" in seen[3][2]
    assert "kind=browser_policy" in seen[4][2] and "project_id=p1" in seen[4][2]
    assert "project_id=p1" in seen[6][2]


@pytest.mark.asyncio
async def test_debugger_authoring_sizing_and_live_triage_tools_call_expected_routes():
    seen: list[tuple[str, str, str]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.url.query.decode()))
        return httpx.Response(200, json={"ok": True})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1", default_project_id="p1"),
        transport=httpx.MockTransport(handler),
    )
    assert json.loads(await run_endpoint_tool(tool("script_debug_session_start_draft"), client=client, payload={"script": {}}))["error"]["code"] == "confirmation_required"
    assert json.loads(await run_endpoint_tool(tool("project_secret_create"), client=client, path_params={"id": "p1"}, payload={"name": "api_token", "value": "secret"}, confirm=True))["error"]["code"] == "reason_required"

    calls = [
        (tool("script_debug_session_start_draft"), {"payload": {"log_level": "trace", "script": {"name": "Draft"}}, "confirm": True}),
        (tool("script_debug_session_start_saved"), {"path_params": {"id": "scr-1"}, "payload": {"log_level": "trace"}, "confirm": True}),
        (tool("replay_session_get"), {"path_params": {"session_id": "dbg-1"}}),
        (tool("replay_session_export"), {"path_params": {"session_id": "dbg-1"}, "query": {"format": "log"}}),
        (tool("replay_session_step"), {"path_params": {"session_id": "dbg-1"}, "payload": {"mode": "over"}, "confirm": True}),
        (tool("replay_session_breakpoints_update"), {"path_params": {"session_id": "dbg-1"}, "payload": {"breakpoints": []}, "confirm": True}),
        (tool("replay_session_options_update"), {"path_params": {"session_id": "dbg-1"}, "payload": {"break_on_failure": True}, "confirm": True}),
        (tool("dsl_actions_list"), {}),
        (tool("dsl_config_defaults"), {}),
        (tool("correlation_diagnose"), {"payload": {"exchanges": []}}),
        (tool("script_repair_preview"), {"path_params": {"id": "scr-1"}, "payload": {}}),
        (tool("script_secret_status"), {"path_params": {"id": "scr-1"}}),
        (tool("scenario_size_from_goal"), {"payload": {"target_tps": 50, "avg_response_ms": 200}}),
        (tool("run_preflight"), {"payload": {"scenario_id": "sc-1"}}),
        (tool("run_live_error_evidence"), {"path_params": {"id": "run-1"}, "query": {"limit": 20}}),
        (tool("run_live_transaction_detail"), {"path_params": {"id": "run-1", "event_id": "ev-9"}}),
        (tool("run_group_runtime_settings_update"), {"path_params": {"id": "run-1", "group": "g1"}, "payload": {"extended_log": "advanced_trace"}, "confirm": True}),
    ]
    for spec, kwargs in calls:
        result = json.loads(await run_endpoint_tool(spec, client=client, **kwargs))
        assert result["ok"] is True

    assert [(method, path) for method, path, _ in seen] == [
        ("POST", "/api/v1/scripts/debug/sessions"),
        ("POST", "/api/v1/scripts/scr-1/debug/sessions"),
        ("GET", "/api/v1/replay/sessions/dbg-1"),
        ("GET", "/api/v1/replay/sessions/dbg-1/export"),
        ("POST", "/api/v1/replay/sessions/dbg-1/step"),
        ("PATCH", "/api/v1/replay/sessions/dbg-1/breakpoints"),
        ("PATCH", "/api/v1/replay/sessions/dbg-1/options"),
        ("GET", "/api/v1/dsl/actions"),
        ("GET", "/api/v1/dsl/config-defaults"),
        ("POST", "/api/v1/correlations/diagnose"),
        ("POST", "/api/v1/scripts/scr-1/repairs/preview"),
        ("GET", "/api/v1/scripts/scr-1/secret-status"),
        ("POST", "/api/v1/scenarios/size-from-goal"),
        ("POST", "/api/v1/tests/preflight"),
        ("GET", "/api/v1/tests/run-1/errors/evidence"),
        ("GET", "/api/v1/tests/run-1/transactions/live/ev-9"),
        ("PATCH", "/api/v1/tests/run-1/groups/g1/runtime-settings"),
    ]
    assert "format=log" in seen[3][2]


@pytest.mark.asyncio
async def test_config_catalog_tools_call_expected_routes():
    seen: list[tuple[str, str, str]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.url.query.decode()))
        return httpx.Response(200, json={"ok": True})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    for spec, query in [
        (tool("dsl_config_catalog"), {"scope": "scenario", "protocol": "http"}),
        (tool("script_import_settings_fields"), {"protocol": "soap"}),
    ]:
        assert spec.mutating is False
        assert json.loads(await run_endpoint_tool(spec, client=client, query=query))["ok"] is True

    assert [(method, path) for method, path, _ in seen] == [
        ("GET", "/api/v1/dsl/config-catalog"),
        ("GET", "/api/v1/scripts/import/settings/fields"),
    ]
    assert "scope=scenario" in seen[0][2]


RUNTIME_OVERRIDE_REFERENCE = "docs/RUNTIME_SETTINGS_PARITY.md#runtime-override-rows"


@pytest.mark.parametrize("name", ["scenario_create", "scenario_update", "run_create", "execution_plan_create", "execution_plan_update"])
def test_runtime_settings_writers_describe_override_fields(name):
    description = tool(name).description
    assert "override_fields" in description
    assert "whole section" in description
    assert "dsl_config_catalog" in description
    assert RUNTIME_OVERRIDE_REFERENCE in description


@pytest.mark.parametrize("name", ["execution_plan_create", "execution_plan_update"])
def test_execution_plan_writers_describe_entry_credential_rules(name):
    description = tool(name).description
    assert "{{secret.NAME}}" in description
    assert "[REDACTED]" in description
    assert "letter case" in description


@pytest.mark.parametrize("name", [
    "script_debug_session_start_draft",
    "script_debug_session_start_saved",
    "script_replay_session_start_draft",
    "script_replay_session_start_saved",
    "script_browser_replay_draft",
    "script_browser_replay_saved",
])
def test_session_start_tools_describe_runtime_overrides(name):
    description = tool(name).description
    assert "payload.runtime_overrides" in description
    assert "override_fields" in description
    assert RUNTIME_OVERRIDE_REFERENCE in description


def test_group_runtime_settings_update_describes_its_payload():
    description = tool("run_group_runtime_settings_update").description
    assert "not started" in description
    assert "payload.fields" in description
    assert "payload.expected_revision" in description


@pytest.mark.asyncio
@pytest.mark.parametrize("importer,expected_path,validate_only", [
    ("postman", "/api/v1/scripts/import/postman", False),
    ("k6", "/api/v1/scripts/import/k6", False),
    ("asyncapi", "/api/v1/scripts/import/asyncapi", False),
    ("postman", "/api/v1/scripts/import/postman/validate", True),
    ("recorder", "/api/v1/scripts/import/recorder/validate", True),
])
async def test_expanded_file_importers_and_validators(tmp_path: Path, importer: str, expected_path: str, validate_only: bool):
    sample = tmp_path / "collection.json"
    sample.write_text('{"info":{"name":"demo"}}')
    seen: list[str] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request.url.path)
        return httpx.Response(200, json={"ok": True})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    result = json.loads(await run_file_import_tool(importer, str(sample), validate_only=validate_only, confirm=not validate_only, client=client))
    assert result["ok"] is True
    assert seen == [expected_path]


def test_inputs_tools_registered():
    by_name = {tool.name: tool for tool in ENDPOINT_TOOLS}
    assert by_name["scenario_effective_inputs"].method == "POST"
    assert by_name["scenario_effective_inputs"].path == "/scenarios/effective-inputs"
    assert by_name["run_inputs_get"].method == "GET"
    assert by_name["run_inputs_get"].path == "/tests/{id}/inputs"


@pytest.mark.asyncio
async def test_data_pool_rows_import_requires_confirmation_unless_dry_run(tmp_path: Path):
    from apexload_mcp.tools import run_data_pool_rows_import_tool

    rows = tmp_path / "rows.csv"
    rows.write_text("email\na@example.test\n", encoding="utf-8")
    seen: list[str] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request.url.path)
        return httpx.Response(200, json={"dry_run": True, "row_count": 1})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))

    blocked = json.loads(await run_data_pool_rows_import_tool("pool-1", str(rows), client=client))
    assert blocked["ok"] is False
    assert blocked["error"]["code"] == "confirmation_required"
    assert seen == []

    preview = json.loads(await run_data_pool_rows_import_tool("pool-1", str(rows), dry_run=True, client=client))
    assert preview["ok"] is True
    assert preview["data"] == {"dry_run": True, "row_count": 1}
    assert seen == ["/api/v1/data-pools/pool-1/rows/import"]

    from apexload_mcp import tools

    class Registry:
        def __init__(self):
            self.handlers = {}

        def tool(self, *, name, description):
            def register(handler):
                self.handlers[name] = handler
                return handler
            return register

    registry = Registry()
    tools.register_endpoint_tools(registry)
    assert "data_pool_rows_import" in registry.handlers
    assert "data_pool_rows_export" in registry.handlers
    via_registry = json.loads(await registry.handlers["data_pool_rows_import"]("pool-1", str(rows), dry_run=False))
    assert via_registry["error"]["code"] == "confirmation_required"


@pytest.mark.asyncio
async def test_data_pool_rows_import_posts_multipart_fields(tmp_path: Path):
    from apexload_mcp.tools import run_data_pool_rows_import_tool

    rows = tmp_path / "rows.csv"
    rows.write_text("a@example.test\tpro\n", encoding="utf-8")
    captured: list[tuple[bytes, bytes]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        captured.append((request.url.raw_path, await request.aread()))
        return httpx.Response(200, json={"imported": 1})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    result = json.loads(
        await run_data_pool_rows_import_tool(
            "pool 1",
            str(rows),
            mode="append",
            delimiter="tab",
            header=False,
            columns=["email", "tier"],
            confirm=True,
            client=client,
        )
    )
    assert result["ok"] is True
    assert len(captured) == 1
    raw_path, body = captured[0]
    assert raw_path == b"/api/v1/data-pools/pool%201/rows/import"
    for expected in (
        b'name="file"',
        b"rows.csv",
        b'name="mode"',
        b"append",
        b'name="delimiter"',
        b"tab",
        b'name="header"',
        b"false",
        b'name="columns"',
        b"email,tier",
        b'name="dry_run"',
        b"false",
    ):
        assert expected in body


@pytest.mark.asyncio
async def test_data_pool_rows_import_replace_requires_reason(tmp_path: Path):
    from apexload_mcp.tools import run_data_pool_rows_import_tool

    rows = tmp_path / "rows.csv"
    rows.write_text("email\na@example.test\n", encoding="utf-8")
    seen: list[str] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request.url.path)
        return httpx.Response(200, json={"replaced": 1})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))

    blocked = json.loads(await run_data_pool_rows_import_tool("pool-1", str(rows), mode="replace", confirm=True, client=client))
    assert blocked["ok"] is False
    assert blocked["error"]["code"] == "reason_required"
    assert seen == []

    allowed = json.loads(
        await run_data_pool_rows_import_tool(
            "pool-1",
            str(rows),
            mode="replace",
            confirm=True,
            reason="reseed for release test",
            client=client,
        )
    )
    assert allowed["ok"] is True
    assert seen == ["/api/v1/data-pools/pool-1/rows/import"]


@pytest.mark.asyncio
async def test_data_pool_rows_import_rejects_unknown_mode_and_delimiter(tmp_path: Path):
    from apexload_mcp.tools import run_data_pool_rows_import_tool

    rows = tmp_path / "rows.csv"
    rows.write_text("email\na@example.test\n", encoding="utf-8")
    seen: list[str] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request.url.path)
        return httpx.Response(200, json={})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))

    bad_mode = json.loads(await run_data_pool_rows_import_tool("pool-1", str(rows), mode="merge", confirm=True, client=client))
    bad_delimiter = json.loads(await run_data_pool_rows_import_tool("pool-1", str(rows), delimiter="semicolon", confirm=True, client=client))
    missing_columns = json.loads(await run_data_pool_rows_import_tool("pool-1", str(rows), header=False, confirm=True, client=client))

    for result in (bad_mode, bad_delimiter, missing_columns):
        assert result["ok"] is False
        assert result["error"]["code"] == "invalid_argument"
    assert seen == []


@pytest.mark.asyncio
async def test_data_pool_rows_export_calls_export_route():
    seen: list[tuple[str, str, str]] = []
    csv_body = "email\na@example.test\n"

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.url.query.decode()))
        return httpx.Response(200, text=csv_body, headers={"content-type": "text/csv; charset=utf-8"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    result = json.loads(await run_endpoint_tool(tool("data_pool_rows_export"), path_params={"id": "pool-1"}, query={"status": "active"}, client=client))

    assert result["ok"] is True
    assert seen == [("GET", "/api/v1/data-pools/pool-1/rows/export", "status=active")]
    assert result["data"]["text_preview"] == csv_body


@pytest.mark.parametrize("name", [
    "script_replay_draft",
    "script_replay_saved",
    "script_browser_replay_draft",
    "script_browser_replay_saved",
    "script_debug_session_start_draft",
    "script_debug_session_start_saved",
    "script_replay_session_start_draft",
    "script_replay_session_start_saved",
])
def test_replay_and_debug_tools_describe_linked_data_pool_samples(name):
    description = tool(name).description
    assert "data_pool" in description
    assert "bounded sample" in description
    assert "linked-data-pool:<dataset>" in description
    # The row limit is per data pool; the byte and value budgets are the script's.
    assert "up to 10,000 rows of each data pool" in description
    assert "within 8 MiB and 2,000,000 values" in description
    assert "shared equally among the script's links" in description
    assert "10,000 rows and 8 MiB" not in description


def test_data_pool_link_tools_describe_links():
    assert "type data_pool with pool_id" in tool("script_create").description
    assert "type data_pool with pool_id" in tool("script_update").description
    names = {item.name for item in ENDPOINT_TOOLS}
    assert "scenario_data_pools" not in names and "scenario_data_pools_update" not in names
    assert "scenario_data_bindings_retired" in tool("scenario_create").description
    assert "scenario_data_bindings_retired" in tool("scenario_update").description
    assert "a scenario has no bindings to inherit" in tool("run_create").description
    effective = tool("scenario_effective_inputs").description
    for text in ["source data_pool", "layer script", "data_pool_link_empty", "data_pool_link_unreadable", "binding_empty_column"]:
        assert text in effective


@pytest.mark.asyncio
async def test_data_pool_get_describes_and_passes_run_columns():
    description = tool("data_pool_get").description
    for text in ["query.run_columns=true", "row_columns", "empty_columns", "scanned_rows", "complete"]:
        assert text in description
    seen: list[tuple[str, str, str]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.url.query.decode()))
        return httpx.Response(200, json={"data_pool": {"id": "pool-1"}, "run_columns": {"columns": ["email"], "complete": True}})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    result = json.loads(await run_endpoint_tool(tool("data_pool_get"), path_params={"id": "pool-1"}, query={"run_columns": "true"}, client=client))
    assert result["ok"] is True
    assert seen == [("GET", "/api/v1/data-pools/pool-1", "run_columns=true")]


@pytest.mark.asyncio
async def test_data_pool_create_describes_and_passes_a_client_id():
    description = tool("data_pool_create").description
    for text in ["payload.id is optional", "UUID", "409", "data_pool_id_exists"]:
        assert text in description
    seen: list[tuple[str, str, dict]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, json.loads(request.content)))
        return httpx.Response(409, json={"error": "a data pool with this id already exists", "code": "data_pool_id_exists"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    payload = {"id": "5b1d6f20-7c3a-4e8b-9d2f-1a0c9e8d7b6a", "name": "Customers"}
    result = json.loads(await run_endpoint_tool(tool("data_pool_create"), payload=payload, confirm=True, client=client))
    assert seen == [("POST", "/api/v1/data-pools", payload)]
    assert result["ok"] is False
    assert "data_pool_id_exists" in json.dumps(result)


@pytest.mark.asyncio
async def test_data_pool_delete_describes_and_passes_its_preconditions():
    description = tool("data_pool_delete").description
    for text in ["query.if_updated_at", "query.if_rows_revision", "query.if_columns", "data_pool.columns", "as a list or its JSON text", "data_pool_changed", "data_pool_in_use"]:
        assert text in description
    seen: list[tuple[str, str, dict]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, dict(request.url.params)))
        return httpx.Response(409, json={"error": "the data pool changed since it was read; read it again", "code": "data_pool_changed"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    query = {"if_updated_at": "2026-11-17T10:00:00.123456Z", "if_rows_revision": "3", "if_columns": '["email","tier"]'}
    result = json.loads(await run_endpoint_tool(tool("data_pool_delete"), path_params={"id": "pool-1"}, query=query, confirm=True, reason="retired", client=client))
    assert seen == [("DELETE", "/api/v1/data-pools/pool-1", query)]
    assert result["ok"] is False
    assert "data_pool_changed" in json.dumps(result)


@pytest.mark.asyncio
@pytest.mark.parametrize("columns, sent", [
    (["email", "tier"], '["email","tier"]'),
    (("email",), '["email"]'),
    # An empty list is still a precondition: dropped, the delete would be unconditional.
    ([], "[]"),
    ('["email","tier"]', '["email","tier"]'),
])
async def test_data_pool_delete_sends_if_columns_as_one_json_array(columns, sent):
    seen: list[list[tuple[str, str]]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(list(request.url.params.multi_items()))
        return httpx.Response(200, json={"deleted": "pool-1"})

    client = APEXLoadClient(APEXLoadClientConfig(base_url="http://storm.test/api/v1"), transport=httpx.MockTransport(handler))
    result = json.loads(await run_endpoint_tool(tool("data_pool_delete"), path_params={"id": "pool-1"}, query={"if_columns": columns}, confirm=True, reason="retired", client=client))
    assert result["ok"] is True
    assert seen == [[("if_columns", sent)]]


@pytest.mark.asyncio
async def test_support_tools_expose_only_caller_routes_and_scope_default_project():
    paths = {spec.path for spec in ENDPOINT_TOOLS}
    assert "/support/status" in paths
    assert "/support/requests" in paths
    assert not any(
        path.startswith("/integrations/admin-support")
        or path.startswith("/system/support")
        or path.startswith("/system/settings/admin-support")
        for path in paths
    )

    seen: list[httpx.Request] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        if request.method == "GET":
            return httpx.Response(200, json={"enabled": True, "configured": True, "allow_agent_requests": True})
        return httpx.Response(201, json={"id": "sup_1", "status": "open", "delivery_status": "accepted", "created_at": "2026-11-22T00:00:00Z"})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1", default_project_id="p1"),
        transport=httpx.MockTransport(handler),
    )

    status_res = json.loads(await run_endpoint_tool(tool("support_status"), client=client))
    assert status_res["ok"] is True
    assert str(seen[-1].url) == "http://storm.test/api/v1/support/status"

    blocked = json.loads(
        await run_endpoint_tool(
            tool("support_request_create"),
            payload={"category": "assistance", "title": "Help", "description": "Details"},
            client=client,
        )
    )
    assert blocked["ok"] is False and blocked["error"]["code"] == "confirmation_required"
    assert len(seen) == 1

    bad_payload = json.loads(
        await run_endpoint_tool(
            tool("support_request_create"),
            payload=None,
            confirm=True,
            client=client,
        )
    )
    assert bad_payload["ok"] is False and bad_payload["error"]["code"] == "invalid_argument"
    assert len(seen) == 1

    caller_payload = {"category": "assistance", "title": "Help", "description": "Details"}
    created = json.loads(
        await run_endpoint_tool(
            tool("support_request_create"),
            payload=caller_payload,
            confirm=True,
            client=client,
        )
    )
    assert created["ok"] is True
    assert "project_id" not in caller_payload and "source" not in caller_payload
    assert str(seen[-1].url) == "http://storm.test/api/v1/support/requests"
    sent_default = json.loads(seen[-1].content)
    assert sent_default["project_id"] == "p1"
    assert sent_default["source"] == "mcp"
    assert sent_default["surface"] == "mcp"

    # Spoofed human UI sources (including single mixed-case keys) are clamped to "mcp" so bearer-token / dev-bypass MCP clients cannot bypass allow_agent_requests.
    for spoofed_payload in (
        {"category": "assistance", "title": "Help", "description": "Details", "source": "operator_ui"},
        {"category": "assistance", "title": "Help", "description": "Details", "source": "ai_companion"},
        {"category": "assistance", "title": "Help", "description": "Details", "Source": "operator_ui", "Surface": "web"},
    ):
        await run_endpoint_tool(
            tool("support_request_create"),
            payload=spoofed_payload,
            confirm=True,
            client=client,
        )
        clamped = json.loads(seen[-1].content)
        assert clamped["source"] == "mcp"
        assert "Source" not in clamped and "Surface" not in clamped

    # Case-colliding duplicate keys and non-ASCII Unicode EqualFold keys (e.g. U+017F 'ſ') are rejected before any HTTP call.
    count_before = len(seen)
    for colliding in (
        {"source": "mcp", "Source": "operator_ui", "category": "assistance", "title": "Help", "description": "Details"},
        {"surface": "mcp", "Surface": "web", "category": "assistance", "title": "Help", "description": "Details"},
        {"\u017fource": "operator_ui", "category": "assistance", "title": "Help", "description": "Details"},
    ):
        rejected = json.loads(
            await run_endpoint_tool(
                tool("support_request_create"),
                payload=colliding,
                confirm=True,
                client=client,
            )
        )
        assert rejected["ok"] is False and rejected["error"]["code"] == "invalid_argument"
    assert len(seen) == count_before

    await run_endpoint_tool(
        tool("support_request_create"),
        payload={"category": "assistance", "title": "Help", "description": "Details", "source": "agent_api", "surface": "ci-bot"},
        confirm=True,
        client=client,
    )
    sent_agent = json.loads(seen[-1].content)
    assert sent_agent["source"] == "agent_api" and sent_agent["surface"] == "ci-bot"

    # Resource-scoped and explicit-empty-project payloads (including mixed-case keys) do not receive default_project_id.
    for custom in (
        {"category": "bug", "title": "Bug", "description": "Details", "test_id": "run-2"},
        {"category": "bug", "title": "Bug", "description": "Details", "Test_ID": "run-2"},
        {"category": "bug", "title": "Bug", "description": "Details", "script_id": "scr-2"},
        {"category": "bug", "title": "Bug", "description": "Details", "replay_session_id": "dbg-2"},
        {"category": "bug", "title": "Bug", "description": "Details", "project_id": ""},
        {"category": "bug", "title": "Bug", "description": "Details", "Project_ID": ""},
    ):
        await run_endpoint_tool(tool("support_request_create"), payload=custom, confirm=True, client=client)
        sent = json.loads(seen[-1].content)
        assert sent.get("project_id", "") == ""


@pytest.mark.asyncio
async def test_rca_mapping_tools_reach_their_routes_and_gate_decisions() -> None:
    seen: list[tuple[str, str, str]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.url.query.decode()))
        return httpx.Response(200, json={"ok": True})

    client = APEXLoadClient(
        APEXLoadClientConfig(base_url="http://storm.test/api/v1", default_project_id="p1"),
        transport=httpx.MockTransport(handler),
    )
    definition = {"dependency": "http:api.shop.local", "node_id": "workload:shop/api", "decision": "approved"}
    for name, kwargs in [
        ("rca_mapping_create", {"payload": {"name": "api", "definition": definition}}),
        ("rca_mapping_update", {"path_params": {"id": "m1"}, "payload": {"name": "api", "revision": 1, "definition": definition}}),
        ("rca_mapping_delete", {"path_params": {"id": "m1"}, "query": {"revision": 2}, "confirm": True}),
    ]:
        refused = json.loads(await run_endpoint_tool(tool(name), client=client, **kwargs))
        assert refused["ok"] is False and seen == [], name

    for name, kwargs in [
        ("rca_mapping_candidates", {}),
        ("rca_mapping_list", {"query": {"limit": 100}}),
        ("rca_mapping_get", {"path_params": {"id": "m1"}}),
        ("rca_mapping_create", {"payload": {"name": "api", "definition": definition}, "confirm": True}),
        ("rca_mapping_update", {"path_params": {"id": "m1"}, "payload": {"name": "api", "revision": 1, "definition": definition}, "confirm": True}),
        ("rca_mapping_delete", {"path_params": {"id": "m1"}, "query": {"revision": 2}, "confirm": True, "reason": "made by mistake"}),
    ]:
        result = json.loads(await run_endpoint_tool(tool(name), client=client, **kwargs))
        assert result["ok"] is True, name

    assert [(method, path) for method, path, _ in seen] == [
        ("GET", "/api/v1/analysis/rca-mapping-candidates"),
        ("GET", "/api/v1/analysis/rca-mappings"),
        ("GET", "/api/v1/analysis/rca-mappings/m1"),
        ("POST", "/api/v1/analysis/rca-mappings"),
        ("PUT", "/api/v1/analysis/rca-mappings/m1"),
        ("DELETE", "/api/v1/analysis/rca-mappings/m1"),
    ]
    assert all("project_id=p1" in query for _, _, query in seen)
    assert "revision=2" in seen[-1][2]
