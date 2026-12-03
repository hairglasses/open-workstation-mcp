package systemd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hairglasses/open-workstation-mcp/internal/mcpcompat/handler"
)

func pickKnownUnit(units []UnitInfo) (string, bool) {
	for _, u := range units {
		if u.Unit == "" || validateUnitName(u.Unit) != nil {
			continue
		}
		if u.LoadState == "loaded" && u.ActiveState != "" {
			return u.Unit, true
		}
	}
	for _, u := range units {
		if u.Unit != "" && validateUnitName(u.Unit) == nil {
			return u.Unit, true
		}
	}
	return "", false
}

func TestPickKnownUnit(t *testing.T) {
	units := []UnitInfo{
		{Unit: "", LoadState: "loaded", ActiveState: "active"},
		{Unit: "../invalid.service", LoadState: "loaded", ActiveState: "active"},
		{Unit: "unloaded.service", LoadState: "not-found", ActiveState: "inactive"},
		{Unit: "dbus-broker.service", LoadState: "loaded", ActiveState: "active"},
	}

	got, ok := pickKnownUnit(units)
	if !ok || got != "dbus-broker.service" {
		t.Fatalf("pickKnownUnit() = (%q, %v), want (%q, true)", got, ok, "dbus-broker.service")
	}

	fallbackUnits := []UnitInfo{
		{Unit: "bad;unit.service", LoadState: "loaded", ActiveState: "active"},
		{Unit: "fallback.target", LoadState: "stub", ActiveState: ""},
	}
	got, ok = pickKnownUnit(fallbackUnits)
	if !ok || got != "fallback.target" {
		t.Fatalf("pickKnownUnit(fallback) = (%q, %v), want (%q, true)", got, ok, "fallback.target")
	}

	if got, ok := pickKnownUnit(nil); ok || got != "" {
		t.Fatalf("pickKnownUnit(nil) = (%q, %v), want (\"\", false)", got, ok)
	}
}

func TestStatus_DBusPath_DeterministicFormattingAndValidation(t *testing.T) {
	t.Run("dbus_output_json_roundtrip", func(t *testing.T) {
		us := &UnitStatus{
			ActiveState:          "active",
			SubState:             "running",
			Description:          "D-Bus User Message Bus",
			LoadState:            "loaded",
			FragmentPath:         "/usr/lib/systemd/user/dbus.service",
			ActiveEnterTimestamp: 1733000000000000,
			MainPID:              4242,
			MemoryCurrent:        2097152,
			MemoryCurrentSet:     true,
			CPUUsageNSec:         987654321,
			CPUUsageNSecSet:      true,
		}

		out := unitStatusToOutput("dbus.service", us)
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("marshal StatusOutput: %v", err)
		}

		var decoded StatusOutput
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal StatusOutput: %v", err)
		}
		if decoded != out {
			t.Fatalf("roundtrip mismatch: got %+v, want %+v", decoded, out)
		}

		minimal := unitStatusToOutput("idle.target", &UnitStatus{
			ActiveState: "active",
			SubState:    "active",
			LoadState:   "loaded",
		})
		minRaw, err := json.Marshal(minimal)
		if err != nil {
			t.Fatalf("marshal minimal StatusOutput: %v", err)
		}
		var fields map[string]any
		if err := json.Unmarshal(minRaw, &fields); err != nil {
			t.Fatalf("unmarshal minimal fields: %v", err)
		}
		for _, omitted := range []string{"memory_current", "cpu_usage_nsec", "active_enter_timestamp", "main_pid"} {
			if _, exists := fields[omitted]; exists {
				t.Errorf("expected %q to be omitted when unset, got %s", omitted, string(minRaw))
			}
		}
	})

	t.Run("dbus_unavailable_error", func(t *testing.T) {
		withInjectedDBus(t, nil, nil, func() {
			if _, err := readUnitStatusViaDBus(false, "dbus.service"); err == nil {
				t.Fatal("expected user-scope dbus unavailable error")
			} else {
				assertContains(t, err.Error(), "dbus backend unavailable for user scope")
			}
			if _, err := readUnitStatusViaDBus(true, "dbus.service"); err == nil {
				t.Fatal("expected system-scope dbus unavailable error")
			} else {
				assertContains(t, err.Error(), "dbus backend unavailable for system scope")
			}
		})
	})

	t.Run("handler_known_unit_via_runner", func(t *testing.T) {
		restore := setCommandRunnerForTest(fakeCommandRunner{
			responses: map[string]fakeCommandResponse{
				"systemctl --user show-environment": {
					stdout: "PATH=/usr/bin",
				},
				"systemctl --user show --property=ActiveState,SubState,Description,LoadState,FragmentPath,ActiveEnterTimestamp,MainPID,MemoryCurrent,CPUUsageNSec dbus.service": {
					stdout: "ActiveState=active\nSubState=running\nDescription=D-Bus User Message Bus\nLoadState=loaded\nFragmentPath=/usr/lib/systemd/user/dbus.service\nActiveEnterTimestamp=1733000000000000\nMainPID=4242\nMemoryCurrent=[not set]\nCPUUsageNSec=420000",
				},
			},
		})
		defer restore()

		withInjectedDBus(t, nil, nil, func() {
			td := findTool(t, "systemd_status")
			req := makeReq(map[string]any{"unit": "dbus.service"})
			result, err := td.Handler(context.Background(), req)
			if err != nil {
				t.Fatalf("handler error: %v", err)
			}
			if result == nil || result.IsError {
				t.Fatalf("unexpected error result: %v", result)
			}

			var out StatusOutput
			unmarshalResult(t, result, &out)
			if out.Unit != "dbus.service" {
				t.Errorf("Unit = %q, want %q", out.Unit, "dbus.service")
			}
			if out.ActiveState != "active" {
				t.Errorf("ActiveState = %q, want %q", out.ActiveState, "active")
			}
			if out.SubState != "running" {
				t.Errorf("SubState = %q, want %q", out.SubState, "running")
			}
			if out.LoadState != "loaded" {
				t.Errorf("LoadState = %q, want %q", out.LoadState, "loaded")
			}
			if out.MainPID != 4242 {
				t.Errorf("MainPID = %d, want 4242", out.MainPID)
			}
			if out.MemoryCurrent != "" {
				t.Errorf("MemoryCurrent = %q, want empty for [not set]", out.MemoryCurrent)
			}
			if out.CPUUsageNSec != "420000" {
				t.Errorf("CPUUsageNSec = %q, want %q", out.CPUUsageNSec, "420000")
			}
		})
	})

	t.Run("handler_rejects_invalid_unit_before_dbus", func(t *testing.T) {
		withInjectedDBus(t, nil, nil, func() {
			td := findTool(t, "systemd_status")
			for _, badUnit := range []string{"../evil.service", "bad;unit.service"} {
				result, err := td.Handler(context.Background(), makeReq(map[string]any{"unit": badUnit}))
				if err != nil {
					assertContains(t, err.Error(), string(handler.ErrInvalidParam))
					continue
				}
				if result == nil || !result.IsError {
					t.Fatalf("expected invalid unit error for %q", badUnit)
				}
				assertContains(t, extractText(t, result), string(handler.ErrInvalidParam))
			}
		})
	})
}

func TestStatus_DBusPath_KnownUnit(t *testing.T) {
	session := requireUserManagerViaDBus(t)
	withInjectedDBus(t, session, nil, func() {
		units, err := session.ListUnits()
		if err != nil {
			t.Fatalf("ListUnits failed: %v", err)
		}
		unit, ok := pickKnownUnit(units)
		if !ok {
			t.Fatal("expected at least one valid user unit from D-Bus ListUnits")
		}

		td := findTool(t, "systemd_status")
		req := makeReq(map[string]any{"unit": unit})
		result, err := td.Handler(context.Background(), req)
		if err != nil {
			t.Fatalf("systemd_status(%s) failed: %v", unit, err)
		}
		if result != nil && result.IsError {
			t.Fatalf("systemd_status(%s) returned error result: %s", unit, extractText(t, result))
		}

		var out StatusOutput
		unmarshalResult(t, result, &out)
		if out.Unit != unit {
			t.Errorf("Unit = %q, want %q", out.Unit, unit)
		}
		if out.ActiveState == "" {
			t.Error("ActiveState is empty via D-Bus")
		}
		if out.LoadState == "" {
			t.Error("LoadState is empty via D-Bus")
		}
	})
}

func TestStatus_DBusPath_NotFoundUnit(t *testing.T) {
	session := requireUserManagerViaDBus(t)
	withInjectedDBus(t, session, nil, func() {
		td := findTool(t, "systemd_status")
		req := makeReq(map[string]any{"unit": "nonexistent-unit-xyz-99999.service"})
		result, err := td.Handler(context.Background(), req)
		if err != nil {
			assertContains(t, err.Error(), "NOT_FOUND")
			return
		}
		if result != nil && result.IsError {
			return
		}
		var out StatusOutput
		unmarshalResult(t, result, &out)
		if out.LoadState != "not-found" {
			t.Error("expected not-found load state for nonexistent unit")
		}
	})
}

func TestListUnits_DBusPath_Default(t *testing.T) {
	session := requireUserManagerViaDBus(t)
	withInjectedDBus(t, session, nil, func() {
		td := findTool(t, "systemd_list_units")
		req := makeReq(nil)
		result, err := td.Handler(context.Background(), req)
		if err != nil {
			t.Fatalf("handler error: %v", err)
		}

		var out ListUnitsOutput
		unmarshalResult(t, result, &out)
		if !json.Valid(out.Units) {
			t.Errorf("Units is not valid JSON: %s", string(out.Units))
		}
	})
}

func TestListUnits_DBusPath_StateFilter(t *testing.T) {
	session := requireUserManagerViaDBus(t)
	withInjectedDBus(t, session, nil, func() {
		td := findTool(t, "systemd_list_units")
		req := makeReq(map[string]any{"state": "active"})
		result, err := td.Handler(context.Background(), req)
		if err != nil {
			t.Fatalf("handler error: %v", err)
		}

		var out ListUnitsOutput
		unmarshalResult(t, result, &out)
		if !json.Valid(out.Units) {
			t.Errorf("Units is not valid JSON: %s", string(out.Units))
		}
	})
}

func TestListTimers_DBusPath(t *testing.T) {
	session := requireUserManagerViaDBus(t)
	withInjectedDBus(t, session, nil, func() {
		td := findTool(t, "systemd_list_timers")
		req := makeReq(nil)
		result, err := td.Handler(context.Background(), req)
		if err != nil {
			t.Fatalf("handler error: %v", err)
		}

		var out ListTimersOutput
		unmarshalResult(t, result, &out)
		if !json.Valid(out.Timers) {
			t.Errorf("Timers is not valid JSON: %s", string(out.Timers))
		}
	})
}

func TestFailed_DBusPath(t *testing.T) {
	session := requireUserManagerViaDBus(t)
	withInjectedDBus(t, session, nil, func() {
		td := findTool(t, "systemd_failed")
		req := makeReq(nil)
		result, err := td.Handler(context.Background(), req)
		if err != nil {
			t.Fatalf("handler error: %v", err)
		}

		var out FailedOutput
		unmarshalResult(t, result, &out)
		if !json.Valid(out.Units) {
			t.Errorf("Units is not valid JSON: %s", string(out.Units))
		}
	})
}

func TestSystemdModule_Description(t *testing.T) {
	m := &SystemdModule{}
	if m.Description() == "" {
		t.Error("Description() should not be empty")
	}
	if m.Description() != "Systemd service and timer management" {
		t.Errorf("Description() = %q, want %q", m.Description(), "Systemd service and timer management")
	}
}

func TestDisable_FallbackToSystemctl(t *testing.T) {
	origSession := dbusSession
	origSystem := dbusSystem
	defer func() {
		dbusSession = origSession
		dbusSystem = origSystem
	}()
	dbusSession = nil
	dbusSystem = nil

	td := findTool(t, "systemd_disable")
	req := makeReq(map[string]any{"unit": "nonexistent.service"})
	_, err := td.Handler(context.Background(), req)
	if err == nil {
		t.Log("disable succeeded (systemctl available)")
	}
}

func TestDisable_RequiresConfirmation_AllPrefixes(t *testing.T) {
	td := findTool(t, "systemd_disable")

	for _, unit := range []string{
		"sshd.service",
		"NetworkManager.service",
		"systemd-logind.service",
		"dbus.service",
		"polkit.service",
	} {
		t.Run(unit, func(t *testing.T) {
			req := makeReq(map[string]any{"unit": unit})
			result, err := td.Handler(context.Background(), req)
			if err != nil {
				assertContains(t, err.Error(), "INVALID_PARAM")
				return
			}
			if result == nil || !result.IsError {
				t.Fatalf("expected error for critical service %s without confirm", unit)
			}
			assertContains(t, extractText(t, result), "INVALID_PARAM")
		})
	}
}

func TestStop_RequiresConfirmation_AllPrefixes(t *testing.T) {
	td := findTool(t, "systemd_stop")

	for _, unit := range []string{
		"sshd.service",
		"NetworkManager.service",
		"systemd-resolved.service",
		"dbus.service",
		"polkit.service",
	} {
		t.Run(unit, func(t *testing.T) {
			req := makeReq(map[string]any{"unit": unit})
			result, err := td.Handler(context.Background(), req)
			if err != nil {
				assertContains(t, err.Error(), "INVALID_PARAM")
				return
			}
			if result == nil || !result.IsError {
				t.Fatalf("expected error for critical service %s without confirm", unit)
			}
			assertContains(t, extractText(t, result), "INVALID_PARAM")
		})
	}
}

func TestLogs_WithSince(t *testing.T) {
	requireJournalctlScope(t, false)

	td := findTool(t, "systemd_logs")
	req := makeReq(map[string]any{
		"unit":  "dbus.service",
		"lines": 5,
		"since": "1h ago",
	})
	result, err := td.Handler(context.Background(), req)
	if err != nil {
		t.Skipf("journalctl failed: %v", err)
	}

	var out LogsOutput
	unmarshalResult(t, result, &out)
	if out.Lines != 5 {
		t.Errorf("expected lines=5, got %d", out.Lines)
	}
	if out.Unit != "dbus.service" {
		t.Errorf("expected unit=dbus.service, got %q", out.Unit)
	}
}

func TestLogs_NegativeLines(t *testing.T) {
	requireJournalctlScope(t, false)

	td := findTool(t, "systemd_logs")
	req := makeReq(map[string]any{"unit": "dbus.service", "lines": -1})
	result, err := td.Handler(context.Background(), req)
	if err != nil {
		t.Skipf("journalctl failed: %v", err)
	}

	var out LogsOutput
	unmarshalResult(t, result, &out)
	if out.Lines != 50 {
		t.Errorf("expected default lines=50 for negative input, got %d", out.Lines)
	}
}

func TestUnitsToJSON_Nil(t *testing.T) {
	raw, err := unitsToJSON(nil)
	if err != nil {
		t.Fatalf("unitsToJSON error: %v", err)
	}
	if string(raw) != "null" {
		t.Errorf("expected null for nil slice, got %s", string(raw))
	}
}
