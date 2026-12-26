#!/usr/bin/env python3
"""Run the trials of a plan on the root-cause lab and record them in the corpus.

    collect.py --plan FILE [--corpus DIR] [--api URL] [--apexctl PATH] [--limit N] [--dry-run]

Each trial is one run against the lab: warm-up, steady load, the fault, recovery. When
it is over, `apexctl rca trial add` takes its labels from the plan and from the lab's
fault journal, pins its evidence and records it. This script never reads an analysis.

What is recorded, and what was thrown away, is read from the corpus each time, so an
interrupted collection goes on where it was: run the same command again. An attempt is
thrown away only for a reason the plan lists, and always noted in the corpus's
discards.jsonl first.

Standard library only. See README.md beside this file.
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

import rcafaults
from rcalab import REPO, Lab, LabError, run, utc, without_paths, write_json

STATE_SCHEMA = "apexload.rca_collection.v1"
POLL = 5            # seconds between two looks at a run
LOOKS = 5           # tries to look at it
QUIET = 60          # seconds between the probe before a fault, whose load differs by kind, and the fault: the span of the longest query
START_WAIT = 600    # seconds a run may take to come up
END_WAIT = 1800     # seconds a run may take to end once its phases are over
ADD_WAIT = 1800     # seconds its archive and analysis may take
ENDED = {"COMPLETE", "FAILED", "ABORTED"}
UNDER_WAY = {"INITIALIZING", "STARTING", "RUNNING", "PAUSED", "STOPPING", "SHAKEOUT"}


class Discard(Exception):
    """An attempt that is no trial, and why. Nothing an analysis said is a reason."""

    def __init__(self, reason: str, detail: str) -> None:
        super().__init__(f"{reason}: {detail}")
        self.reason, self.detail = reason, detail


class ControllerError(LabError):
    """The controller failed, which says nothing about a fault."""


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *_args, **_kwargs):
        return None  # The credentials are for the controller that was named.


class Controller:
    """The runs of an APEX Load controller; the credentials are apexctl's."""

    def __init__(self, api: str) -> None:
        self.api = api.rstrip("/")
        local = urllib.parse.urlsplit(self.api).hostname in ("127.0.0.1", "localhost", "::1")
        self.opener = urllib.request.build_opener(NoRedirect, *([urllib.request.ProxyHandler({})] if local else []))

    def call(self, method: str, path: str, body: dict | None = None) -> dict:
        request = urllib.request.Request(self.api + "/api/v1" + path, method=method, data=None if body is None else json.dumps(body).encode())
        request.add_header("Content-Type", "application/json")
        for name, value in (("X-APEXLoad-API-Key", os.environ.get("APEXLOAD_API_KEY", "")), ("Authorization", os.environ.get("APEXLOAD_BEARER_TOKEN", ""))):
            if value.strip():
                request.add_header(name, ("Bearer " if name == "Authorization" else "") + value.strip())
        try:
            with self.opener.open(request, timeout=60) as response:
                return json.load(response)
        except urllib.error.HTTPError as err:
            raise ControllerError(f"the controller refused {method} {path} ({err.code}): {err.read(600).decode(errors='replace')}") from None
        except (OSError, ValueError) as err:
            raise ControllerError(f"the controller did not answer {method} {path}: {err}") from None

    def create(self, request: dict) -> str:
        return self.call("POST", "/tests", request)["id"]

    def start(self, run_id: str) -> None:
        self.call("POST", f"/tests/{urllib.parse.quote(run_id, safe='')}/start")

    def status(self, run_id: str) -> str:
        for left in reversed(range(LOOKS)):
            try:
                return str(self.call("GET", f"/tests/{urllib.parse.quote(run_id, safe='')}")["status"]).upper()
            except LabError:
                # A look that fails once does not cost a trial.
                if not left:
                    raise
                time.sleep(POLL)
        raise AssertionError("unreachable")

    def abort(self, run_id: str) -> None:
        self.call("POST", f"/tests/{urllib.parse.quote(run_id, safe='')}/abort")

    def under_way(self) -> list[dict]:
        return [t for t in self.call("GET", "/tests?active_only=true&limit=2000")["tests"] if str(t["status"]).upper() in UNDER_WAY]


class Collection:
    def __init__(self, lab: Lab, controller: Controller, plan_file: Path, corpus: Path, apexctl: str, execute=run, say=print) -> None:
        self.lab, self.controller, self.corpus, self.apexctl = lab, controller, corpus, apexctl
        self.plan_file, self.execute, self.say = plan_file.absolute(), execute, say
        self.state_file, self.discards_file = lab.state / "collection.json", corpus / "discards.jsonl"
        # apexctl checks the plan and says what its trials are and in which order: this
        # script and the labels cannot disagree on that.
        self.plan = json.loads(execute([apexctl, "rca", "trial", "plan", "--plan", str(self.plan_file)]).stdout)
        for gap in self.plan["gaps"]:
            say("with all of the plan's trials the corpus is not ready: " + gap)
        for trial in self.plan["trials"]:
            for fault in trial["faults"]:
                if fault["kind"] not in rcafaults.FAULTS:
                    raise LabError(f"{trial['id']}: the lab has no fault {fault['kind']!r}")
                if fault["kind"] in rcafaults.ALONE and len(trial["faults"]) > 1:
                    raise LabError(f"{trial['id']}: {fault['kind']} says that the system is well, so it goes with no other fault")
                rcafaults.parameters(fault["kind"], self.changes(fault))
            self.request(trial, 1)

    @staticmethod
    def changes(fault: dict) -> list[str]:
        return [f"{name}={value}" for name, value in fault.get("set", {}).items()]

    def request(self, trial: dict, attempt: int) -> dict:
        path = self.plan_file.parent / trial["run_request"]
        try:
            request = json.loads(path.read_text())
        except (OSError, ValueError) as err:
            raise LabError(f"{trial['id']}: cannot read the run request {path}: {err}") from None
        if not isinstance(request, dict):
            raise LabError(f"{path} is not a run request")
        return {**request, "name": self.run_name(trial, attempt)}

    @staticmethod
    def run_name(trial: dict, attempt: int) -> str:
        return f"rca-trial {trial['seed']} attempt {attempt}"

    # --- what is done already ---------------------------------------------------------

    def recorded(self) -> dict[str, str]:
        return {t["id"]: t["seed"] for t in json.loads((self.corpus / "manifest.json").read_text())["trials"]}

    def discards(self) -> list[dict]:
        try:
            return [json.loads(line) for line in self.discards_file.read_text().splitlines()]
        except FileNotFoundError:
            return []
        except ValueError:
            raise LabError(f"{self.discards_file} has a line that cannot be read: repair it first") from None

    def attempts(self, trial: dict) -> int:
        return sum(d["seed"] == trial["seed"] for d in self.discards())

    def left(self) -> list[dict]:
        recorded, left = self.recorded(), []
        for trial in self.plan["trials"]:
            if trial["id"] not in recorded:
                left.append(trial)
            elif recorded[trial["id"]] != trial["seed"]:
                raise LabError(f"the corpus has another plan's trial {trial['id']}: name this plan's entries differently")
        return left

    # --- the attempt in progress ----------------------------------------------------------

    def state(self) -> dict | None:
        try:
            state = json.loads(self.state_file.read_text())
        except FileNotFoundError:
            return None
        if state.get("schema") != STATE_SCHEMA:
            raise LabError(f"{self.state_file} is not a collection's")
        return state

    def save(self, state: dict, **changes) -> None:
        state.update(changes)
        write_json(self.state_file, state)

    def quiet_down(self, state: dict) -> None:
        """Take out what the attempt put in, and end its run, even if one of them fails."""
        try:
            if state["lab"] == self.lab.owned["run_id"]:
                self.take_out(state)
        finally:
            self.end_run(state)

    def take_out(self, state: dict) -> None:
        kinds = {f["kind"] for f in state["trial"]["faults"]}
        standing, failed = rcafaults.open_faults(self.lab), []
        strange = [f["kind"] for f in standing if f["kind"] not in kinds]
        if strange:
            raise LabError("in force, and not by this collection: " + ", ".join(strange) + "; clear it first")
        for fault in reversed(standing):
            try:
                rcafaults.clear(self.lab, fault, check=False)  # The attempt is no trial, however long it lasted.
            except LabError as err:
                failed.append(f"{fault['kind']}: {err}")
        if failed:
            raise LabError("not taken out: " + "; ".join(failed))

    def end_run(self, state: dict) -> None:
        # A run that was made just before a crash is known by its name only.
        name = self.run_name(state["trial"], state["attempt"])
        mine = {t["id"] for t in self.controller.under_way() if t["id"] == state["run_id"] or t.get("name") == name}
        for run_id in mine:
            self.controller.abort(run_id)
            self.ended(run_id, END_WAIT)

    def ended(self, run_id: str, wait: float) -> str:
        deadline = time.monotonic() + wait
        while (status := self.controller.status(run_id)) not in ENDED:
            if time.monotonic() > deadline:
                raise LabError(f"run {run_id} is still {status}")
            time.sleep(POLL)
        return status

    def discard(self, state: dict, reason: str, detail: str) -> None:
        """Note an attempt as thrown away, if the plan allows that reason, and forget it."""
        # Kept first: whoever goes on after a refusal gets this reason and no other.
        self.save(state, reason=reason, detail=detail)
        trial = state["trial"]
        self.quiet_down(state)
        if reason not in self.plan["discard_reasons"]:
            raise LabError(f"{trial['id']}: {reason} ({detail}), and the plan does not list that as a reason to discard; nothing was discarded")
        if self.attempts(trial) < state["attempt"]:
            line = json.dumps({"trial": trial["id"], "seed": trial["seed"], "class": trial["class"], "attempt": state["attempt"], "reason": reason,
                               # The file is part of the corpus; the state and the journal keep the whole message.
                               "detail": without_paths(detail, {self.lab.state: "<state>"}),
                               "run_id": state["run_id"], "lab": state["lab"], "plan_sha256": state["plan_sha256"], "started_at": state["started_at"], "at": utc()})
            with open(self.discards_file, "a") as log:
                log.write(line + "\n")
                log.flush()
                os.fsync(log.fileno())
        self.state_file.unlink()
        self.say(f"{trial['id']}: attempt {state['attempt']} discarded, {reason}: {detail}")

    def resume(self) -> None:
        """Finish what an earlier collection left: record a run that is whole, or discard it."""
        state = self.state()
        if state is None:
            return
        trial = state["trial"]
        # What a run is labelled with was fixed before it: nothing else may be its plan or
        # its corpus now. An attempt that is only thrown away needs no labels.
        if state.get("corpus") != str(self.corpus):
            raise LabError(f"{trial['id']}: attempt {state['attempt']} is of the corpus {state.get('corpus')}, not {self.corpus}: go on with that one first")
        if state["phase"] == "recording" and state.get("plan_sha256") != self.plan["plan_sha256"]:
            raise LabError(f"{trial['id']}: run {state['run_id']} waits to be recorded, and was made for another plan than this one, or before it was edited: "
                           f"go on with the plan as it was, or give the run up by removing {self.state_file}")
        self.say(f"{trial['id']}: going on after attempt {state['attempt']}, which was {state['phase']}")
        if state["phase"] == "recording":
            self.record(state)
        else:
            self.discard(state, state.get("reason", "interrupted"), state.get("detail", "the collection stopped while the attempt was running"))

    # --- one trial ------------------------------------------------------------------------

    def attempt(self, trial: dict) -> bool:
        """Run a trial once; whether it was recorded."""
        used = self.attempts(trial)
        if used >= self.plan["attempts"]:
            raise LabError(f"{trial['id']} was discarded {used} times, and the plan allows {self.plan['attempts']} attempts: see {self.discards_file}")
        others = self.controller.under_way()
        if others:
            raise LabError("another run would share the generator: " + ", ".join(f"{t.get('name')} ({t['id']})" for t in others))
        if rcafaults.open_faults(self.lab):
            raise LabError("a fault is in force: rcafaults.py clear")
        number = used + 1
        state = {"schema": STATE_SCHEMA, "trial": trial, "attempt": number, "phase": "running", "run_id": None, "lab": self.lab.owned["run_id"],
                 "journal": str(self.lab.journal_file), "started_at": utc(), "plan_sha256": self.plan["plan_sha256"], "corpus": str(self.corpus)}
        request = self.request(trial, number)
        self.save(state)
        try:
            self.save(state, run_id=self.controller.create(request))
            self.say(f"{trial['id']}: attempt {number}, run {state['run_id']}")
            self.phases(state)
        except Discard as why:
            self.discard(state, why.reason, why.detail)
            return False
        except BaseException:
            # The attempt is lost, and is noted as such when the collection goes on. No
            # fault or load is left behind meanwhile, if that can be helped.
            with contextlib.suppress(LabError):
                self.quiet_down(state)
            raise
        self.save(state, phase="recording")
        self.record(state)
        return True

    def phases(self, state: dict) -> None:
        run_id, seconds, faults = state["run_id"], self.plan["phases_seconds"], state["trial"]["faults"]
        self.controller.start(run_id)
        deadline = time.monotonic() + START_WAIT
        while (status := self.controller.status(run_id)) != "RUNNING":
            if status in ENDED or time.monotonic() > deadline:
                raise Discard("run_failed", f"the run did not come up: {status}")
            time.sleep(POLL)
        before = seconds["warm_up"] + seconds["steady"]
        quiet = min(QUIET, before)
        self.stay(run_id, before - quiet, "before the fault")
        entries, began = [], []

        def ready() -> None:
            # The first one starts the phase, once what its probe did has passed.
            if not began:
                self.stay(run_id, quiet, "before the fault")
                began.append(time.monotonic())
        try:
            for fault in faults:
                entries.append(rcafaults.apply(self.lab, fault["kind"], self.changes(fault), with_others=bool(entries), before_it=ready, unfelt=fault.get("unfelt", False)))
        except ControllerError:
            raise
        except LabError as err:
            raise Discard("fault_unverified", str(err)) from None
        # A restart ends by itself, so its end is watched for at once. With other faults it
        # cannot be told from theirs, and counts until they are out.
        if [entry["kind"] for entry in entries] == ["restart"]:
            self.clear(entries.pop())
        if any(rcafaults.FAULTS[entry["kind"]].in_run for entry in entries):
            # Once what the probes sent has passed.
            self.stay(run_id, min(QUIET, max(0, seconds["fault"] - (time.monotonic() - began[0])) / 2), "with the fault in force")
            for entry in entries:
                try:
                    met = rcafaults.meets_run(self.lab, entry)
                except LabError as err:
                    raise Discard("fault_unverified", str(err)) from None
                if not met:
                    raise Discard("fault_unverified", f"{entry['kind']}: {entry['error']}")
        self.stay(run_id, seconds["fault"] - (time.monotonic() - began[0]), "with the fault in force")
        for entry in reversed(entries):
            self.clear(entry)
        self.stay(run_id, seconds["recovery"], "while the system recovered")
        # It ends when its own duration is over, as a run that nobody watches would.
        status = self.ended(run_id, END_WAIT)
        if status != "COMPLETE":
            raise Discard("run_failed", f"the run ended as {status}")

    def clear(self, entry: dict) -> None:
        """Take out a fault that is to be a label: it must have been there until then."""
        entry = rcafaults.clear(self.lab, entry)
        if not entry["verified"]:
            raise Discard("fault_unverified", f"{entry['kind']}: {entry['error']}")
        if not entry["clear_verified"]:
            raise Discard("fault_not_cleared", f"{entry['kind']} was taken out, and its effect had not gone")

    def stay(self, run_id: str, seconds: float, during: str) -> None:
        """Wait, as long as the run goes on."""
        deadline = time.monotonic() + seconds
        while True:
            status = self.controller.status(run_id)
            if status != "RUNNING":
                raise Discard("run_failed", f"the run was {status} {during}; its duration must cover every phase")
            left = deadline - time.monotonic()
            if left <= 0:
                return
            time.sleep(min(POLL, left))

    def record(self, state: dict) -> None:
        """Have apexctl label the run and add it. If it cannot, the attempt stays to be recorded."""
        self.execute([self.apexctl, "rca", "trial", "add", "--corpus", str(self.corpus), "--plan", str(self.plan_file), "--trial", state["trial"]["id"],
                      "--run", state["run_id"], "--journal", state["journal"], "--api", self.controller.api, "--timeout", f"{ADD_WAIT}s"], timeout=ADD_WAIT + 60)
        self.state_file.unlink()
        self.say(f"{state['trial']['id']}: recorded")

    def collect(self, limit: int | None = None) -> int:
        """Collect what is left, or so many trials of it."""
        if any(fault["kind"] == "generator" for trial in self.left() for fault in trial["faults"]):
            self.lab.generator()  # Whether one is named and runs is said now, and not in the middle of a run.
        self.resume()
        done = 0
        for trial in self.left():
            if limit is not None and done >= limit:
                break
            while not self.attempt(trial):
                pass
            done += 1
        return done


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--plan", type=Path, required=True)
    parser.add_argument("--corpus", type=Path, default=REPO / "docs/qa/rca-eval")
    parser.add_argument("--api", default="http://127.0.0.1:8080", help="the controller, whose data directory is the corpus's (%(default)s)")
    parser.add_argument("--apexctl", default="apexctl", help="the apexctl to use, built from this commit")
    parser.add_argument("--limit", type=int, help="stop after so many trials")
    parser.add_argument("--dry-run", action="store_true", help="check the plan and print what is left, touching nothing")
    args = parser.parse_args()
    if args.limit is not None and args.limit < 1:
        parser.error("--limit must be 1 or more")
    lab = Lab()
    try:
        collection = Collection(lab, Controller(args.api), args.plan, args.corpus.absolute(), args.apexctl)
        if args.dry_run:
            left = collection.left()
            for trial in left:
                print(f"{trial['id']:24} {trial['split']:12} {', '.join(f['kind'] for f in trial['faults'])}")
            hours = len(left) * sum(collection.plan["phases_seconds"].values()) / 3600
            print(f"{len(left)} of {len(collection.plan['trials'])} trials left: {hours:.1f} hours of phases alone")
            return
        # Held throughout: nobody else changes the lab during a trial.
        with lab.lock():
            if not lab.nodes() or not lab.owned["ready"]:
                raise LabError("the lab is not running: rcalab.py up")
            done = collection.collect(args.limit)
        print(f"{done} trials recorded; {len(collection.left())} left, {len(collection.discards())} attempts discarded in all")
    except LabError as err:
        raise SystemExit(f"collect: {err}") from None
    except KeyboardInterrupt:
        raise SystemExit("collect: stopped; the same command goes on, and discards the attempt that was running") from None


if __name__ == "__main__":
    main()
