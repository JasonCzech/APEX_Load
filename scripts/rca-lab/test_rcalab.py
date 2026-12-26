"""Unit tests of the lab's ownership, preflight and objects. Docker, kind and kubectl are fakes."""
import json
import re
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import rcalab
import rcamanifests
from rcalab import GIB, Lab, LabError

NODE, OTHER = "a" * 64, "b" * 64
PINS = {name: f"example/{name}@sha256:{'0' * 64}" for name in ("node", *rcamanifests.THIRD_PARTY)}


class Host:
    """A host with one Docker engine. Every command run is kept."""

    def __init__(self):
        self.commands, self.containers, self.images = [], {}, dict.fromkeys(PINS.values(), "sha256:pulled")
        self.images["postgres:16"] = "sha256:someone-elses"
        self.info = {"ID": "engine-1", "NCPU": 8, "MemTotal": 16 * GIB, "OSType": "linux", "Architecture": "aarch64"}
        self.fail, self.built = None, "sha256:built"
        self.generator = {"Id": GENERATOR, "Config": {"Labels": None}, "State": {"Running": True, "StartedAt": "t1"}, "HostConfig": {"NanoCpus": 0, "CpuQuota": 0}}

    def __call__(self, argv, *, timeout=60, check=True, text=None, env=None, cwd=None):
        self.commands.append(argv)
        code, out, err = 0, "", ""
        if self.fail and self.fail(argv):
            code, err = 1, "it failed"
        elif argv[:2] == ["docker", "info"]:
            out = json.dumps(self.info)
        elif argv[:3] == ["docker", "container", "inspect"]:
            if self.generator and argv[-1] in ("gen", GENERATOR):
                out = json.dumps([self.generator])
            else:
                code, err = 1, "Error response from daemon: No such container: " + argv[-1]
        elif argv[:2] == ["docker", "update"]:
            self.generator["HostConfig"]["CpuQuota"] = int(argv[argv.index("--cpu-quota") + 1])
        elif argv[:2] == ["docker", "exec"] and argv[2] == GENERATOR:
            out = "usage_usec 12\nnr_periods 3\nnr_throttled 1\n"
        elif argv[:2] == ["docker", "ps"]:
            cluster = next(a for a in argv if a.startswith("label=")).split("=")[-1]
            out = "\n".join(c for c, owner in self.containers.items() if owner == cluster)
        elif argv[:3] == ["docker", "image", "inspect"]:
            if argv[-1] in self.images:
                out = self.images[argv[-1]]
            else:
                code, err = 1, "Error: No such image: " + argv[-1]
        elif argv[:3] == ["docker", "image", "tag"]:
            self.images[argv[4]] = self.images[argv[3]]
        elif argv[:3] == ["docker", "image", "rm"]:
            del self.images[argv[3]]
        elif argv[:2] == ["docker", "build"]:
            self.images[argv[argv.index("--tag") + 1]] = self.built
        elif argv[:3] == ["kind", "create", "cluster"]:
            self.containers[NODE] = argv[argv.index("--name") + 1]
            Path(argv[argv.index("--kubeconfig") + 1]).write_text("private")
        elif argv[:3] == ["kind", "delete", "cluster"]:
            self.containers = {c: n for c, n in self.containers.items() if n != argv[argv.index("--name") + 1]}
        if check and code:
            raise LabError(err)
        return subprocess.CompletedProcess(argv, code, out, err)

    def ran(self, *start):
        return [c for c in self.commands if c[:len(start)] == list(start)]


GENERATOR = "c" * 64


class LabCase(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.state = Path(directory.name) / "state"
        self.host = Host()
        self.imported = []
        for target, value in (("read_images", lambda *_: dict(PINS)), ("stream_import", lambda tag, *_: self.imported.append(tag))):
            patch = mock.patch.object(rcalab, target, value)
            patch.start()
            self.addCleanup(patch.stop)
        for target, value in (("shutil.which", lambda tool: "/bin/" + tool), ("shutil.disk_usage", lambda _: mock.Mock(free=100 * GIB))):
            patch = mock.patch("rcalab." + target, value)
            patch.start()
            self.addCleanup(patch.stop)

    def lab(self):
        lab = Lab(self.state, self.host)
        lab.wait_until_answering = lambda: None
        return lab

    def up(self):
        # Port 0 is always free.
        self.lab().up({"gateway": 0, "prometheus": 0}, say=lambda _: None)

    def down(self):
        self.lab().down(say=lambda _: None)

    def record(self):
        return json.loads((self.state / "ownership.json").read_text())


class ClockTest(LabCase):
    def test_skew_is_the_nodes_time_less_this_hosts(self):
        self.up()
        lab, times = self.lab(), iter((100.0, 100.4))
        with mock.patch("rcalab.time.time", lambda: next(times)), mock.patch.object(Lab, "node", lambda _, *args: "102.700000000\n" if args == ("date", "+%s.%N") else ""):
            self.assertAlmostEqual(lab.clock_skew_ms(), 2500)


class OwnershipTest(LabCase):
    def test_up_records_what_it_makes_and_down_removes_only_that(self):
        self.host.containers[OTHER] = "someone-elses-cluster"
        before = dict(self.host.images)
        self.up()
        record = self.record()
        self.assertTrue(record["ready"])
        self.assertEqual(record["node_id"], NODE)
        self.assertEqual(sorted(record["images"]), sorted(self.imported))
        self.assertTrue(all(record["images"].values()))
        create = self.host.ran("kind", "create", "cluster")[0]
        self.assertIn(str(self.state / "kubeconfig"), create)
        for command in self.host.ran("kubectl"):
            self.assertEqual(command[1:5], ["--kubeconfig", str(self.state / "kubeconfig"), "--context", "kind-" + record["cluster"]])
        self.assertFalse(any("pull" in c for c in self.host.commands))

        self.host.commands.clear()
        self.down()
        self.assertEqual(self.host.containers, {OTHER: "someone-elses-cluster"})
        self.assertEqual(self.host.images, before)
        self.assertEqual(self.host.ran("kind"), [["kind", "delete", "cluster", "--name", record["cluster"], "--kubeconfig", str(self.state / "kubeconfig")]])
        self.assertFalse(any("prune" in c or "--force" in c or "-f" in c for c in self.host.commands))
        self.assertFalse((self.state / "ownership.json").exists())

    def agent(self, token="secret-token"):
        self.lab().agent(18500, "collector-1", "a2V5", token, say=lambda _: None)

    def test_the_agent_is_the_labs_and_goes_with_it(self):
        before = dict(self.host.images)
        self.up()
        self.agent()
        tag = "apexrca-lab/collector-agent:" + self.record()["run_id"]
        self.assertEqual(self.record()["images"][tag], "sha256:built")
        self.assertIn(tag, self.imported)
        self.assertFalse(any("secret-token" in word for command in self.host.commands for word in command))
        # A second one, for another token or after the source changed: built and loaded
        # again, and the image before it does not stay behind without a name.
        self.host.built = "sha256:changed"
        self.agent("another")
        self.assertEqual(self.record()["images"][tag], "sha256:changed")
        self.assertEqual(self.imported.count(tag), 2)
        self.assertEqual(self.host.ran("docker", "image", "rm"), [["docker", "image", "rm", tag]])
        self.assertEqual(sum("delete" in c for c in self.host.ran("kubectl")), 2)
        self.down()
        self.assertEqual(self.host.images, before)

    def test_an_agent_that_was_not_loaded_is_built_again_and_still_removed(self):
        before = dict(self.host.images)
        self.up()
        with mock.patch.object(rcalab, "stream_import", side_effect=LabError("no")), self.assertRaises(LabError):
            self.agent()
        self.agent()
        self.assertEqual(sum("collector-agent" in tag for tag in self.imported), 1)
        self.down()
        self.assertEqual(self.host.images, before)

    def test_an_agent_does_not_replace_an_image_that_is_not_the_labs(self):
        self.up()
        self.agent()
        tag = "apexrca-lab/collector-agent:" + self.record()["run_id"]
        self.host.images[tag] = "sha256:another"
        with self.assertRaisesRegex(LabError, "now another image"):
            self.agent()
        self.assertEqual(self.host.images[tag], "sha256:another")

    def test_no_agent_without_a_lab(self):
        with self.assertRaisesRegex(LabError, "no lab"):
            self.agent()

    def test_a_second_up_is_refused(self):
        self.up()
        self.host.commands.clear()
        with self.assertRaisesRegex(LabError, "run down first"):
            self.up()
        self.assertEqual(self.host.commands, [])

    def test_down_cleans_up_after_an_up_that_failed_anywhere(self):
        before = dict(self.host.images)
        steps = (["go", "build"], ["docker", "build"], ["docker", "image", "tag"], ["kind", "create"], ["kubectl"])
        for step in steps:
            with self.subTest(step=step):
                self.host.fail = lambda argv, step=step: argv[:len(step)] == step
                with self.assertRaises(LabError):
                    self.up()
                self.assertFalse(self.record()["ready"])
                self.host.fail = None
                self.down()
                self.assertEqual((self.host.containers, self.host.images), ({}, before))

    def test_down_touches_nothing_it_cannot_be_sure_of(self):
        self.up()
        good = self.record()
        def record(**changes):
            (self.state / "ownership.json").write_text(json.dumps({**good, **changes}))
        def refused(message):
            self.host.commands.clear()
            with self.assertRaisesRegex(LabError, message):
                self.down()
            self.assertEqual(self.host.ran("kind") + self.host.ran("docker", "image"), [])
        for changes in ({"cluster": "someone-elses-cluster"}, {"run_id": "x"}, {"run_id": "0" * 12}, {"images": {"postgres:16": None}},
                        {"node_id": "someone-elses"}, {"engine_id": ""}, {"schema": "other"}):
            with self.subTest(changes=changes):
                record(**changes)
                refused("does not describe one lab")
        (self.state / "ownership.json").write_text("{")
        refused("cannot be read")
        record()
        self.host.info["ID"] = "engine-2"
        refused("not the Docker engine")
        self.host.info["ID"] = "engine-1"
        self.host.containers[OTHER] = good["cluster"]
        refused("does not name")

    def test_down_leaves_a_tag_that_was_given_to_another_image(self):
        self.up()
        tag = next(t for t in self.record()["images"] if "/sut:" in t)
        self.host.images[tag] = "sha256:another"
        with self.assertRaisesRegex(LabError, "now another image"):
            self.down()
        self.assertIn(tag, self.host.images)
        self.assertTrue((self.state / "ownership.json").exists())

    def test_down_without_a_lab(self):
        with self.assertRaisesRegex(LabError, "no lab"):
            self.down()
        self.assertEqual(self.host.commands, [])

    def test_down_closes_the_journal_and_keeps_it(self):
        self.up()
        lab = self.lab()
        lab.save_fault({"id": "1", "kind": "cpu", "cleared_at": None})
        self.down()
        journal = json.loads(lab.journal_file.read_text())
        self.assertEqual(journal["schema"], rcalab.JOURNAL_SCHEMA)
        self.assertIsNotNone(journal["faults"][0]["cleared_at"])

    def test_the_generator_is_the_one_that_was_named(self):
        self.up()
        lab = self.lab()
        with mock.patch.dict("os.environ"):
            rcalab.os.environ.pop("RCALAB_GENERATOR", None)
            with self.assertRaisesRegex(LabError, "RCALAB_GENERATOR"):
                lab.generator()
        with mock.patch.dict("os.environ", {"RCALAB_GENERATOR": "gen"}):
            self.assertEqual(lab.generator(), {"id": GENERATOR, "started_at": "t1", "quota_us": 0})
            self.assertEqual(lab.generator_cpu(GENERATOR), {"usage_usec": 12, "nr_periods": 3, "nr_throttled": 1})
            lab.limit_generator(GENERATOR, 5000)
            self.assertEqual(lab.generator()["quota_us"], 5000)
            lab.limit_generator(GENERATOR, 0)
            self.assertEqual(lab.generator()["quota_us"], 0)
            whole = json.dumps(self.host.generator)
            for part, change, message in (("HostConfig", {"NanoCpus": 10 ** 9}, "limit of its own"), ("State", {"Running": False}, "not running"),
                                          ("Config", {"Labels": {rcalab.CLUSTER_LABEL: "x"}}, "cluster's node")):
                with self.subTest(message), self.assertRaisesRegex(LabError, message):
                    self.host.generator = json.loads(whole)
                    self.host.generator[part].update(change)
                    lab.generator()

    def test_down_lifts_the_generators_limit(self):
        for there in (True, False):
            with self.subTest(there=there):
                self.up()
                lab = self.lab()
                self.host.generator = {"HostConfig": {"CpuQuota": 5000}} if there else None
                lab.save_fault({"id": "1", "kind": "generator", "cleared_at": None, "evidence": {"before": {"container": GENERATOR}}})
                self.host.commands.clear()
                self.down()
                self.assertEqual(self.host.ran("docker", "update"), [["docker", "update", "--cpu-quota", "-1", GENERATOR]] if there else [])
                self.assertEqual(self.host.containers, {})

    def test_one_command_at_a_time(self):
        with self.lab().lock(), self.assertRaisesRegex(LabError, "another command"):
            self.up()


class PreflightTest(LabCase):
    def test_refuses_when_the_host_is_short(self):
        cases = (("CPUs", {"NCPU": 5}), ("memory", {"MemTotal": 10 * GIB - 1}), ("arm64 or amd64", {"Architecture": "riscv64"}))
        for message, info in cases:
            with self.subTest(message=message), mock.patch.dict(self.host.info, info), self.assertRaisesRegex(LabError, message):
                self.up()
        with mock.patch("rcalab.shutil.disk_usage", lambda _: mock.Mock(free=20 * GIB - 1)), self.assertRaisesRegex(LabError, "free disk"):
            self.up()
        with mock.patch("rcalab.shutil.which", lambda tool: tool != "kind"), self.assertRaisesRegex(LabError, "kind is not installed"):
            self.up()
        self.assertFalse((self.state / "ownership.json").exists())
        self.assertEqual(self.host.ran("docker", "build") + self.host.ran("kind") + self.host.ran("go"), [])

    def test_names_the_images_to_fetch_and_fetches_none(self):
        del self.host.images[PINS["kafka"]]
        with mock.patch.object(rcalab, "read_images", lambda: {**PINS, "otel-collector": None}):
            _, problems = self.lab().preflight({}, rcalab.read_images())
        self.assertEqual(len(problems), 2)
        self.assertTrue(any("docker pull " + PINS["kafka"] in p for p in problems))
        self.assertTrue(any(p.startswith("otel-collector has no pinned image") for p in problems))
        self.assertFalse(any("pull" in c for c in self.host.commands))

    def test_a_port_in_use(self):
        with rcalab.socket.socket() as taken:
            taken.bind(("127.0.0.1", 0))
            taken.listen()
            _, problems = self.lab().preflight({"gateway": taken.getsockname()[1]}, {})
        self.assertRegex(problems[0], "in use")


class PinsTest(unittest.TestCase):
    def test_images_are_pinned_and_the_broker_is_the_fixtures(self):
        images = rcalab.read_images()
        fixture = (rcalab.REPO / "scripts/kafka-management-fixture.py").read_text()
        self.assertEqual(images["kafka"], "apache/kafka@" + re.search(r"^INDEX = '(sha256:[a-f0-9]{64})'", fixture, re.M)[1])

    def test_a_tag_is_no_pin(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "images.json"
            path.write_text(json.dumps({**PINS, "kafka": "apache/kafka:3.9.2"}))
            with self.assertRaisesRegex(LabError, "pinned"):
                rcalab.read_images(path)


class ObjectsTest(unittest.TestCase):
    def setUp(self):
        self.tags = {name: f"apexrca-lab/{name}:0123" for name in ("sut", *rcamanifests.THIRD_PARTY)}
        self.objects = rcamanifests.objects(self.tags, "the-password")
        self.workloads = {o["metadata"]["name"]: o for o in self.objects if o["kind"] in ("Deployment", "StatefulSet")}

    def named(self, kind):
        return {o["metadata"]["name"]: o for o in self.objects if o["kind"] == kind}

    def test_the_admin_port_is_nowhere(self):
        self.assertNotIn("9180", json.dumps(self.objects) + json.dumps(rcamanifests.kind_config(rcalab.DEFAULT_PORTS)))
        self.assertNotIn("APEXRCA_ADMIN", json.dumps(self.objects))

    def test_the_host_publishes_on_loopback_only(self):
        mappings = rcamanifests.kind_config({"gateway": 1, "prometheus": 2})["nodes"][0]["extraPortMappings"]
        self.assertEqual({m["listenAddress"] for m in mappings}, {"127.0.0.1"})
        published = {p["nodePort"] for s in self.named("Service").values() for p in s["spec"]["ports"] if "nodePort" in p}
        self.assertEqual(published, {m["containerPort"] for m in mappings})

    def test_objects_fit_together(self):
        self.assertEqual(set(self.workloads), {*rcamanifests.ROLES, *rcamanifests.THIRD_PARTY})
        self.assertEqual(len({(o["kind"], o["metadata"]["name"]) for o in self.objects}), len(self.objects))
        for name, workload in self.workloads.items():
            spec = workload["spec"]
            pod = spec["template"]["spec"]
            container = pod["containers"][0]
            with self.subTest(name=name):
                self.assertEqual(spec["selector"]["matchLabels"], spec["template"]["metadata"]["labels"])
                self.assertIn(container["image"], self.tags.values())
                self.assertEqual(container["imagePullPolicy"], "Never")
                self.assertEqual({m["name"] for m in container["volumeMounts"]}, {v["name"] for v in pod["volumes"]})
                self.assertTrue({"cpu", "memory"} <= container["resources"]["limits"].keys())
                self.assertFalse(pod["enableServiceLinks"])
                self.assertEqual(pod["automountServiceAccountToken"], "serviceAccountName" in pod)
                if "serviceAccountName" in pod:
                    self.assertIn(pod["serviceAccountName"], self.named("ServiceAccount"))
                for volume in pod["volumes"]:
                    if "configMap" in volume:
                        self.assertIn(volume["configMap"]["name"], self.named("ConfigMap"))
        for name, service in self.named("Service").items():
            ports = {p["containerPort"] for p in self.workloads[name]["spec"]["template"]["spec"]["containers"][0]["ports"]}
            self.assertTrue({p["targetPort"] for p in service["spec"]["ports"]} <= ports, name)

    def test_the_agent_approves_the_labs_prometheus_only(self):
        namespace, secret, config, workload = rcamanifests.agent_objects("image", "http://host.docker.internal:18500", "collector-1", "a2V5", "secret-token")
        target, = json.loads(config["data"]["targets.json"])
        self.assertEqual((target["pack"], target["destination"], target["prometheus"]["endpoint"]), ("prometheus-query", *[rcamanifests.PROMETHEUS_ORIGIN] * 2))
        self.assertEqual(target["prometheus"]["approved_cidrs"], [rcamanifests.SERVICE_RANGE])
        self.assertEqual(secret["stringData"], {"token": "secret-token"})
        self.assertNotIn("secret-token", json.dumps([config, workload]))
        # Nor is it in the namespace whose pods the queries read.
        self.assertNotEqual(namespace["metadata"]["name"], rcamanifests.NAMESPACE)
        self.assertEqual({o["metadata"]["namespace"] for o in (secret, config, workload)}, {namespace["metadata"]["name"]})
        self.assertFalse(workload["spec"]["template"]["spec"]["automountServiceAccountToken"])

    def test_the_password_is_only_in_the_secret(self):
        holders = [o["kind"] for o in self.objects if "the-password" in json.dumps(o)]
        self.assertEqual(holders, ["Secret"])

    def test_the_whole_lab_fits_what_preflight_asks_for(self):
        cpu = memory = 0
        for workload in self.workloads.values():
            limits = workload["spec"]["template"]["spec"]["containers"][0]["resources"]["limits"]
            cpu += int(limits["cpu"][:-1]) if limits["cpu"].endswith("m") else 1000 * int(limits["cpu"])
            memory += int(limits["memory"][:-2]) * (1024 if limits["memory"].endswith("Gi") else 1)
        self.assertLess(cpu, rcalab.MIN_CPUS * 1000)
        self.assertLess(memory, 0.7 * rcalab.MIN_MEMORY / 1024 ** 2)


class QueriesTest(unittest.TestCase):
    def test_a_container_rate_spans_two_of_the_kubelets_samples(self):
        # The kubelet samples a container every 10 to 20 s, and Prometheus reads that
        # every 5 s: a shorter window often has one sample, and a rate of it is nothing.
        queries = json.loads((rcalab.HERE / "queries.json").read_text())
        windows = [int(w) for q in queries for w in re.findall(r"rate\(container_[^[]*\[(\d+)s\]", q["expression"])]
        self.assertEqual(len(windows), 3)
        self.assertGreaterEqual(min(windows), 2 * 20 + 5)

    def test_the_measuring_side_is_not_measured(self):
        # An analysis that names one of the lab's own tools blames no part of the system.
        measuring = {"prometheus", "otel-collector", "exporter", rcamanifests.AGENT}
        tags = dict.fromkeys(("sut", *rcamanifests.THIRD_PARTY), "image")
        kinds = {o["metadata"]["name"]: o["kind"] for o in rcamanifests.objects(tags, "") if o["kind"] in ("Deployment", "StatefulSet")}
        queries = json.loads((rcalab.HERE / "queries.json").read_text())
        checked = 0
        for query in queries:
            for metric, selector in re.findall(r"\b((?:container|go|kube_deployment|kube_pod)_\w+)\{([^}]*)\}", query["expression"]):
                # The exporter reads no StatefulSet, and none restarts in a trial.
                deployments = metric.startswith("kube_")
                label = "deployment" if metric.startswith("kube_deployment") else "pod"
                pattern = re.search(rf'\b{label}=~"([^"]*)"', selector)[1]
                seen = {name for name, kind in kinds.items() if (not deployments or kind == "Deployment")
                        and re.fullmatch(pattern, name + "-7d9f-x2x" if label == "pod" else name)}
                expected = {name for name, kind in kinds.items() if not deployments or kind == "Deployment"} - measuring
                with self.subTest(query=query["name"], metric=metric):
                    self.assertEqual(seen, expected)
                checked += 1
        self.assertEqual(checked, 8)

    def test_a_new_pod_is_seen_as_a_restart_of_its_deployment(self):
        # The pod a restart makes is new, so no counter of its own rises.
        query = next(q for q in json.loads((rcalab.HERE / "queries.json").read_text()) if q["kind"] == "scaling")
        pattern = re.search(r'"deployment", "\$1", "pod", "([^"]+)"', query["expression"])[1]
        self.assertEqual(re.fullmatch(pattern, "service-7d9f8-x2x4k")[1], "service")
        self.assertIn("deployment", query["allowed_labels"])

    def test_a_count_of_waiting_sessions_is_read_over_a_window(self):
        # Waits for the lock come and go within seconds: of the samples of a fault that
        # was there all the time, four in five were 0.
        expression = next(q["expression"] for q in json.loads((rcalab.HERE / "queries.json").read_text()) if q["name"] == "postgres_lock_wait_sessions")
        self.assertRegex(expression, r"avg_over_time\(pg_lock_wait_sessions\{[^}]*\}\[30s\]\)")

    def test_a_wait_for_a_lock_says_where_it_is(self):
        # A label can only be held to a place that the series names.
        query = next(q for q in json.loads((rcalab.HERE / "queries.json").read_text()) if q["name"] == "postgres_lock_wait_sessions")
        self.assertIn('"statefulset", "postgres"', query["expression"])
        self.assertIn("statefulset", query["allowed_labels"])


class MessageTest(unittest.TestCase):
    def test_a_command_that_fails_does_not_name_the_operators_files(self):
        argv = ["kubectl", "--kubeconfig", "/Users/someone/.state/kubeconfig", "--context", "kind-x", "--namespace", "n", "exec", "pod-1", "--", "x"]
        for outcome in ({"side_effect": subprocess.TimeoutExpired(argv, 5)}, {"return_value": subprocess.CompletedProcess(argv, 1, "", "no such pod")}):
            with mock.patch("rcalab.subprocess.run", **outcome), self.assertRaises(LabError) as failed:
                rcalab.run(argv)
            self.assertIn("kubectl exec pod-1", str(failed.exception))
            self.assertNotIn("someone", str(failed.exception))

    def test_containers_are_those_of_the_pods_that_stay(self):
        def pod(app, container, **metadata):
            return {"metadata": {"labels": {"app": app}, **metadata}, "status": {"containerStatuses": [{"containerID": container}]}}
        pods = {"items": [pod("service", "old", deletionTimestamp="now"), pod("service", "new"), pod("gateway", "g")]}
        with tempfile.TemporaryDirectory() as directory, mock.patch.object(Lab, "kubectl", lambda *_, **__: json.dumps(pods)):
            self.assertEqual(Lab(Path(directory)).containers(), {"service": ["new"], "gateway": ["g"]})


if __name__ == "__main__":
    unittest.main()
