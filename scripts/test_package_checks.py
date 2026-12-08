import io
import tarfile
import unittest
from package_checks import check_glibc, check_revision, checked_bytes


class GlibcRequirementsTest(unittest.TestCase):
    def test_reads_requirements_not_definitions_or_glibcxx(self):
        info = (
            "Version definition section contains 1 entry:\n  Name: GLIBC_2.99\n"
            "Version needs section contains 2 entries:\n"
            "  Name: GLIBC_2.34  Flags: none\n  Name: GLIBCXX_3.4  Flags: none\n"
        )
        self.assertEqual(check_glibc(info), "2.34")

    def test_rejects_higher_glibc_and_non_numeric_abi(self):
        for requirement in ("GLIBC_2.35", "GLIBC_ABI_DT_RELR", "GLIBC_PRIVATE"):
            with self.subTest(requirement=requirement), self.assertRaisesRegex(ValueError, requirement):
                check_glibc(f"Version needs section:\n  Name: {requirement}\n")

    def test_rejects_missing_requirements(self):
        with self.assertRaisesRegex(ValueError, "No ELF version needs"):
            check_glibc("Version definition section:\n  Name: GLIBC_2.34\n")


class ReleaseRevisionTest(unittest.TestCase):
    expected = "a" * 40
    clean = ["\tbuild\tvcs=git", "\tbuild\tvcs.modified=false",
             "\tbuild\tvcs.revision=" + expected]

    def test_accepts_exact_clean_git_commit(self):
        check_revision(self.clean, self.expected)

    def test_rejects_invalid_expected_commit(self):
        for invalid in ("", "abc123", "g" * 40, "HEAD"):
            with self.subTest(invalid=invalid), self.assertRaisesRegex(ValueError, "full Git"):
                check_revision(self.clean, invalid)

    def test_rejects_missing_dirty_wrong_and_duplicate_settings(self):
        for build, key in (
            (self.clean[1:], "vcs=git"),
            (self.clean[:1] + self.clean[2:], "vcs.modified"),
            (self.clean[:2], "vcs.revision"),
            (self.clean[:1] + ["\tbuild\tvcs.modified=true"] + self.clean[2:], "vcs.modified"),
            (self.clean[:2] + ["\tbuild\tvcs.revision=" + "b" * 40], "vcs.revision"),
            (self.clean + self.clean[2:], "vcs.revision"),
        ):
            with self.subTest(build=build), self.assertRaisesRegex(ValueError, key):
                check_revision(build, self.expected)


class AttributionArchiveTest(unittest.TestCase):
    def test_missing_empty_or_duplicate_notice_is_rejected(self):
        name = "THIRD-PARTY/example.org/module/NOTICE"
        for contents in ([], [b" "], [b"first", b"second"]):
            with self.subTest(contents=contents), io.BytesIO() as raw:
                with tarfile.open(fileobj=raw, mode="w") as tar:
                    for data in contents:
                        member = tarfile.TarInfo(name)
                        member.size = len(data)
                        tar.addfile(member, io.BytesIO(data))
                raw.seek(0)
                with tarfile.open(fileobj=raw) as tar, self.assertRaisesRegex(ValueError, name):
                    checked_bytes(tar, name)
