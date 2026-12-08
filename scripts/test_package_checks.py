import io
import tarfile
import unittest
from package_checks import check_glibc, checked_bytes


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
