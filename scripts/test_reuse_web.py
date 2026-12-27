import hashlib
import io
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import reuse_web


def git(*args, data=""):
    return subprocess.check_output(["git", *args], text=True, input=data).strip()


class EligibilityTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        cls.addClassCleanup(os.chdir, Path.cwd())
        os.chdir(tmp.name)
        env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull,
                   GIT_AUTHOR_NAME="Test", GIT_AUTHOR_EMAIL="test@example.org",
                   GIT_COMMITTER_NAME="Test", GIT_COMMITTER_EMAIL="test@example.org")
        isolated = patch.dict(os.environ, env, clear=True)
        isolated.start()
        cls.addClassCleanup(isolated.stop)
        git("init", "-q")
        cls.blob = git("hash-object", "-w", "--stdin", data="original")
        cls.changed = git("hash-object", "-w", "--stdin", data="changed")
        for path in ("web/index.html", "server/api/old.go", "server/service/main.go"):
            git("update-index", "--add", "--cacheinfo", f"100644,{cls.blob},{path}")
        cls.base = git("commit-tree", git("write-tree"), "-m", "base")

    def commit(self, *paths, mode="100644", oid=None, remove=None):
        # Build the index directly so symlink and gitlink tests also work on Windows.
        git("read-tree", self.base)
        if remove:
            git("update-index", "--force-remove", "--", remove)
        for path in paths:
            git("update-index", "--add", "--cacheinfo", f"{mode},{oid or self.changed},{path}")
        return git("commit-tree", git("write-tree"), "-p", self.base, "-m", "change")

    def test_only_nonempty_changes_from_a_distinct_ancestor(self):
        head = self.commit("server/service/main.go", "server/integration/job_test.go")
        sibling = self.commit("server/service/instance/job.go")
        self.assertTrue(reuse_web.eligible(self.base, head))
        self.assertTrue(reuse_web.eligible(self.base, sibling))
        self.assertFalse(reuse_web.eligible(self.base[:12], head))
        self.assertFalse(reuse_web.eligible(self.base, head[:12]))
        self.assertFalse(reuse_web.eligible(head, head))
        self.assertFalse(reuse_web.eligible(head, self.base))
        self.assertFalse(reuse_web.eligible(head, sibling))
        self.assertFalse(reuse_web.eligible(self.base, self.commit()))

    def test_mixed_changes(self):
        for path in ("web/index.html", "server/service/job.js", "server/integration/job.go",
                     "server/api/job.go", "server/services/job.go", "server/go.mod"):
            with self.subTest(path=path):
                head = self.commit("server/service/main.go", path)
                self.assertFalse(reuse_web.eligible(self.base, head))

    def test_rename_into_service_and_special_entries(self):
        path = "server/service/new.go"
        renamed = self.commit(path, oid=self.blob, remove="server/api/old.go")
        self.assertFalse(reuse_web.eligible(self.base, renamed))
        moved = self.commit("server/service/instance/main.go", oid=self.blob,
                            remove="server/service/main.go")
        self.assertFalse(reuse_web.eligible(self.base, moved))
        for mode, oid in (("120000", self.blob), ("160000", self.base)):
            with self.subTest(mode=mode):
                self.assertFalse(reuse_web.eligible(self.base, self.commit(path, mode=mode, oid=oid)))


class ExtractWebTest(unittest.TestCase):
    revision = "a" * 40

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        self.archive = root / f"medai-tianqi-{self.revision}.tar.gz"
        self.output = root / "dist"
        self.files = {
            "REVISION": (self.revision + "\n").encode(),
            "server": b"binary",
            "source.tar.gz": b"source",
            "web/index.html": b"<html><head></head></html>",
            "web/assets/app-12345678.js": b"run()",
        }

    def package(self, *, omit=None, corrupt=None, duplicate=None, symlink=None,
                skip_checksum=None, extra_checksum=""):
        sums = "".join(f"{hashlib.sha256(data).hexdigest()}  {name}\n"
                       for name, data in sorted(self.files.items()) if name != skip_checksum)
        files = {"SHA256SUMS": (sums + extra_checksum).encode(), **self.files}
        with tarfile.open(self.archive, "w:gz") as tar:
            for name in ("web", "web/assets"):
                entry = tarfile.TarInfo(name)
                entry.type = tarfile.DIRTYPE
                tar.addfile(entry)
            for name, data in files.items():
                if name == omit:
                    continue
                entry = tarfile.TarInfo(name)
                if name == symlink:
                    entry.type = tarfile.SYMTYPE
                    entry.linkname = "../../outside"
                    tar.addfile(entry)
                    continue
                if name == corrupt:
                    data += b"!"
                entry.size = len(data)
                tar.addfile(entry, io.BytesIO(data))
                if name == duplicate:
                    tar.addfile(entry, io.BytesIO(data))

    def reject(self, **options):
        self.package(**options)
        with self.assertRaises((ValueError, OSError, tarfile.TarError)):
            reuse_web.extract_web(self.archive, self.revision, self.output)
        self.assertFalse(os.path.lexists(self.output))

    def test_extract_only_web(self):
        self.package()
        reuse_web.extract_web(self.archive, self.revision, self.output)
        actual = {p.relative_to(self.output).as_posix(): p.read_bytes()
                  for p in self.output.rglob("*") if p.is_file()}
        self.assertEqual(actual, {k[4:]: v for k, v in self.files.items() if k.startswith("web/")})

    def test_corrupt_or_missing_files(self):
        for name in self.files:
            with self.subTest(corrupt=name):
                self.reject(corrupt=name)
            with self.subTest(missing=name):
                self.reject(omit=name)
        self.reject(omit="SHA256SUMS")

    def test_required_files_missing_from_both_archive_and_manifest(self):
        for name in ("REVISION", "server", "source.tar.gz", "web/index.html"):
            with self.subTest(missing=name):
                self.reject(omit=name, skip_checksum=name)

    def test_manifest_must_match_exactly(self):
        self.reject(skip_checksum="server")
        self.reject(skip_checksum="web/index.html")
        digest = hashlib.sha256(self.files["server"]).hexdigest()
        self.reject(extra_checksum=f"{digest}  server\n")
        self.reject(extra_checksum=f"{digest}  web/missing.js\n")
        self.reject(duplicate="web/index.html")

    def test_wrong_revision_even_with_valid_checksums(self):
        self.files["REVISION"] = b"b" * 40 + b"\n"
        self.reject()

    def test_unsafe_members(self):
        self.reject(symlink="web/assets/app-12345678.js")
        self.files["web/../outside"] = b"escape"
        self.reject()
        self.assertFalse((self.output.parent / "outside").exists())

    def test_reject_deployed_web(self):
        self.files["web/.retained-assets"] = b""
        self.reject()
        del self.files["web/.retained-assets"]
        self.files["web/index.html"] = b'<head><meta name="medai-site" content="old"></head>'
        self.reject()

    def test_use_only_the_verified_main_artifact(self):
        self.package()
        bundle = io.BytesIO()
        with zipfile.ZipFile(bundle, "w") as archive:
            archive.write(self.archive, self.archive.name)
        repo = {"full_name": reuse_web.REPOSITORY, "fork": False}
        run = dict(id=123, path=".github/workflows/medai-tianqi.yml", head_sha=self.revision,
                   repository=repo, head_repository=repo, head_branch="main", event="push",
                   status="completed", conclusion="success", run_number=12)
        artifact = dict(id=987, name=f"medai-tianqi-release-{self.revision}", expired=False,
                        workflow_run={"id": 123},
                        digest="sha256:" + hashlib.sha256(bundle.getvalue()).hexdigest())

        def api(path):
            if path.startswith("workflows/medai-tianqi.yml/runs?"):
                return {"total_count": 1, "workflow_runs": [run]}
            self.assertTrue(path.startswith("runs/123/artifacts?"))
            return {"total_count": 1, "artifacts": [artifact]}

        def download(artifact_id, dest):
            self.assertEqual(artifact_id, 987)
            dest.write_bytes(bundle.getvalue())

        env = dict(GITHUB_REPOSITORY=reuse_web.REPOSITORY, GITHUB_EVENT_NAME="push",
                   GITHUB_REF="refs/heads/main", GITHUB_RUN_NUMBER="13", GH_TOKEN="fixture",
                   PREVIOUS_SHA=self.revision, GITHUB_SHA="b" * 40)
        with (patch.dict(os.environ, env, clear=True),
              patch.object(reuse_web, "eligible", return_value=True),
              patch.object(reuse_web, "api", api),
              patch.object(reuse_web, "download", download)):
            for obj, changes in (
                (os.environ, {"GITHUB_EVENT_NAME": "pull_request"}),
                (os.environ, {"GITHUB_REF": "refs/heads/feature"}),
                (run, {"run_number": 13}), (run, {"event": "workflow_dispatch"}),
                (run, {"conclusion": "failure"}), (run, {"head_sha": "c" * 40}),
                (run, {"head_repository": dict(repo, fork=True)}),
                (artifact, {"expired": True}), (artifact, {"workflow_run": {"id": 999}}),
                (artifact, {"digest": "sha256:" + "0" * 64}),
            ):
                with self.subTest(changes=changes), patch.dict(obj, changes):
                    with self.assertRaises(ValueError):
                        reuse_web.prepare(self.output)
                    self.assertFalse(self.output.exists())
            reuse_web.prepare(self.output)
            self.assertEqual((self.output / "index.html").read_bytes(), self.files["web/index.html"])


if __name__ == "__main__":
    unittest.main()
