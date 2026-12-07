"""跨平台检查工程引用、共享样本与发布阻断；不替代 Swift/Xcode 编译。"""

import json
import os
from pathlib import Path
import plistlib
import re
import subprocess
import unittest
import xml.etree.ElementTree as ET


IOS = Path(__file__).resolve().parents[1]
ROOT = IOS.parent
PROJECT = IOS / "IMNative.xcodeproj/project.pbxproj"


class IOSProjectStaticTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.project = PROJECT.read_text(encoding="utf-8")

    def test_project_object_references_are_defined(self):
        definitions = re.findall(r"^\s*([A-F0-9]{24})\s*(?:/\*.*?\*/\s*)?=\s*\{\s*isa\s*=", self.project, re.M)
        references = set(re.findall(r"\b[A-F0-9]{24}\b", self.project))
        self.assertEqual(len(definitions), len(set(definitions)))
        # Cross-project target/product proxies reference IDs defined by Pods.
        external = set(re.findall(r"remoteGlobalIDString = ([A-F0-9]{24});", self.project))
        self.assertEqual(references - external, set(definitions))
        # 忽略字符串和注释后检查 OpenStep 容器配对，不声称完成编译器语义检查。
        stripped = re.sub(r'"(?:\\.|[^"\\])*"', '""', self.project)
        stripped = re.sub(r"/\*.*?\*/|//[^\n]*", "", stripped, flags=re.S)
        stack = []
        for char in stripped:
            if char in "{(": stack.append(char)
            elif char in "})":
                self.assertTrue(stack)
                self.assertEqual(stack.pop(), "{" if char == "}" else "(")
        self.assertEqual(stack, [])

    def test_all_app_sources_are_in_build_phase(self):
        source_phase = re.search(r"isa = PBXSourcesBuildPhase;.*?files = \((.*?)\);", self.project, re.S).group(1)
        sources = sorted((IOS / "IMNative").glob("*.swift")) + sorted((IOS / "IMNative").glob("*.m"))
        for source in sources:
            reference = re.search(r"([A-F0-9]{24})\s*(?:/\*.*?\*/\s*)?=\s*\{\s*isa = PBXFileReference;[^}]*path = " + re.escape(source.name) + r";", self.project)
            self.assertIsNotNone(reference, source.name)
            build = re.search(r"([A-F0-9]{24})\s*/\*.*?\*/\s*=\s*\{isa = PBXBuildFile; fileRef = " + reference.group(1), self.project)
            self.assertIsNotNone(build, source.name)
            self.assertIn(build.group(1), source_phase)
        self.assertIn("path = Info.plist", self.project)

    def test_app_links_local_core_package_and_scheme(self):
        self.assertRegex(self.project, r"isa = XCLocalSwiftPackageReference;\s*relativePath = Packages/IMCore")
        self.assertRegex(self.project, r"packageProductDependencies = \(\s*AC0000000000000000000001")
        self.assertIn("productRef = AC0000000000000000000001", self.project)
        self.assertIn("import IMCore", (IOS / "IMNative/LoginViewController.swift").read_text(encoding="utf-8"))
        scheme = ET.parse(IOS / "IMNative.xcodeproj/xcshareddata/xcschemes/IMNative.xcscheme")
        references = scheme.findall(".//BuildableReference")
        self.assertTrue(references)
        for reference in references:
            self.assertEqual(reference.attrib["BlueprintIdentifier"], "A50000000000000000000001")
            self.assertIn(reference.attrib["BlueprintIdentifier"], self.project)
        self.assertEqual(scheme.find("LaunchAction").attrib["buildConfiguration"], "Debug")
        podfile = (IOS / "Podfile").read_text(encoding="utf-8")
        self.assertIn("pod 'OpenIMSDK', '3.8.3-hotfix.15'", podfile)
        self.assertIn("pod 'OpenIMSDKCore', :podspec => 'podspecs/OpenIMSDKCore.podspec'", podfile)
        core_spec = (IOS / "podspecs/OpenIMSDKCore.podspec").read_text(encoding="utf-8")
        self.assertRegex(core_spec, r"s\.version\s*=\s*'3\.8\.3-hotfix\.15'")
        self.assertIn("https://www.xn--jprz53bj9s.com/sdks/openim/3.8.3-yike.1/OpenIMCore_v3.8.3-yike.1.xcframework.zip", core_spec)
        self.assertRegex(core_spec, r":sha256\s*=>\s*'[0-9a-f]{64}'")
        self.assertIn("workspace 'IMNative'", podfile)
        self.assertIn('SWIFT_OBJC_BRIDGING_HEADER = "IMNative/IMNative-Bridging-Header.h";', self.project)
        self.assertTrue((IOS / "IMNative/NativeOpenIMBridge.h").is_file())
        self.assertIn('#import "NativeOpenIMBridge.h"', (IOS / "IMNative/IMNative-Bridging-Header.h").read_text(encoding="utf-8"))
        service = (IOS / "IMNative/NativeIMService.swift").read_text(encoding="utf-8")
        self.assertIn("import OpenIMSDK", service)
        self.assertNotIn("canImport(OpenIMSDK)", service)
        self.assertIn("FileProtectionType.completeUntilFirstUserAuthentication", service)
        self.assertNotIn("noFileProtection", service)
        # 官方固定tag的header是静态签名证据；CI可能没有D盘研究缓存，不替代pod编译。
        research = ROOT / ".native-cache/openim-sdk/research"
        if (research / "OIMManager+Message.h").is_file():
            expected = {
                "OIMManager+Message.h": ["+ (OIMMessageInfo *)createTextMessage:", "- (void)sendMessage:", "- (void)getAdvancedHistoryMessageList:", "- (void)findMessageList:"],
                "OIMManager+Conversation.h": ["getAllConversationListWithOnSuccess:", "getConversationListSplitWithOffset:", "getOneConversationWithSessionType:"],
                "OIMManager+Connection.h": ["initSDKWithConfig:", "- (void)unInitSDK;"],
                "OIMSearchParam.h": ["NSString *startClientMsgID", "clientMsgIDList"],
                "core-Open_im_sdk.objc.h": ["Open_im_sdkSetAppBackgroundStatus(", "Open_im_sdkNetworkStatusChanged("],
            }
            for name, signatures in expected.items():
                header = (research / name).read_text(encoding="utf-8")
                for signature in signatures: self.assertIn(signature, header, name + ": " + signature)
        bridge = (IOS / "IMNative/NativeOpenIMBridge.m").read_text(encoding="utf-8")
        self.assertIn("[OIMManager.manager getAllConversationListWithOnSuccess:", bridge)
        header = (IOS / "IMNative/NativeOpenIMBridge.h").read_text(encoding="utf-8")
        self.assertIn("NS_SWIFT_NAME(allConversations(completion:))", header)
        self.assertIn("request.startClientMsgID = cursor", bridge)
        self.assertNotIn("request.lastMinSeq =", bridge)
        self.assertIn("result.status != OIMMessageStatusSendSuccess", bridge)
        for selector in ["removeConversationListener:self", "removeAdvancedMsgListener:self", "Open_im_sdkSetAppBackgroundStatus", "Open_im_sdkNetworkStatusChanged"]:
            self.assertIn(selector, bridge)

    def test_info_plist_and_distribution_identities(self):
        with (IOS / "IMNative/Info.plist").open("rb") as file:
            info = plistlib.load(file)
        self.assertEqual(info["CFBundleIdentifier"], "$(PRODUCT_BUNDLE_IDENTIFIER)")
        self.assertNotIn("NSAppTransportSecurity", info)
        self.assertEqual(info["CFBundleDisplayName"], "$(NATIVE_DISPLAY_NAME)")
        debug = re.search(
            r'A900[0-9A-F]+ /\* Debug \*/ = \{(.*?)\n\t\t\};', self.project, re.S
        ).group(1)
        self.assertIn("PRODUCT_BUNDLE_IDENTIFIER = com.im.nativebootstrap.staging;", debug)
        self.assertNotIn("DEVELOPMENT_TEAM =", debug)
        release = re.search(
            r'A900[0-9A-F]+ /\* Release \*/ = \{(.*?)\n\t\t\};', self.project, re.S
        ).group(1)
        self.assertIn("PRODUCT_BUNDLE_IDENTIFIER = com.ykl.yklapp;", release)
        self.assertIn("DEVELOPMENT_TEAM = 8A6G2VSXD4;", release)
        self.assertIn("SUPPORTED_PLATFORMS = iphoneos;", release)
        self.assertIn('NATIVE_DISPLAY_NAME = "易可聊";', release)
        beta = re.search(
            r'A900[0-9A-F]+ /\* TestFlight \*/ = \{(.*?)\n\t\t\};', self.project, re.S
        ).group(1)
        self.assertIn("PRODUCT_BUNDLE_IDENTIFIER = com.ykl.yklapp.nativetest;", beta)
        self.assertIn("DEVELOPMENT_TEAM = 8A6G2VSXD4;", beta)
        self.assertIn("SUPPORTED_PLATFORMS = iphoneos;", beta)
        self.assertRegex(beta, r"CURRENT_PROJECT_VERSION = [1-9][0-9]*;")
        self.assertRegex(beta, r"MARKETING_VERSION = [0-9]+\.[0-9]+\.[0-9]+;")
        schemes = IOS / "IMNative.xcodeproj/xcshareddata/xcschemes"
        for scheme, configuration in [("IMNative", "Release"), ("IMNative-TestFlight", "TestFlight")]:
            action = ET.parse(schemes / (scheme + ".xcscheme")).find("ArchiveAction")
            self.assertEqual(action.attrib["buildConfiguration"], configuration)
        endpoints = json.loads((ROOT / "contracts/native-bootstrap/v1/runtime-endpoints.json").read_text(encoding="utf-8"))
        login = (IOS / "IMNative/LoginViewController.swift").read_text(encoding="utf-8")
        self.assertIn('private let serverAddress = "' + endpoints["api_base_url"] + '"', login)
        self.assertIn("api.businessPasswordLogin", login)
        self.assertNotIn("api.imToken", login)
        self.assertNotIn("authenticationSucceeded", login)
        service = (IOS / "IMNative/NativeIMService.swift").read_text(encoding="utf-8")
        # IM 签发经过同一业务 owner 和 401 刷新；普通读取不能自行签发。
        self.assertNotIn("api.imToken(", service)
        self.assertEqual(service.count("business.imToken("), 2)  # 启动及独立的单次认证恢复
        business = (IOS / "IMNative/NativeBusiness.swift").read_text(encoding="utf-8")
        self.assertEqual(business.count('request("im/token"'), 1)
        self.assertIn('["platformId": .number(1)]', business)
        self.assertIn("credentialRecoveryBudget.reserve(failure)", service)
        # 媒体临时文件可以清理，但SDK目录/账号数据库不得自动删除。
        self.assertNotRegex(service, r"removeItem\s*\(\s*at:\s*(?:storageDirectory|sdkDirectory|namespace|root|directory)\b")
        self.assertNotIn('removeItem(atPath:', service)

    def test_shared_fixture_bytes_have_not_drifted(self):
        shared = ROOT / "contracts/native-bootstrap/v1/fixtures"
        resources = IOS / "Packages/IMCore/Tests/IMCoreTests/Fixtures"
        shared_files = sorted(p.name for p in shared.glob("*.json"))
        self.assertEqual(shared_files, sorted(p.name for p in resources.glob("*.json")))
        for name in shared_files:
            self.assertEqual((shared / name).read_bytes(), (resources / name).read_bytes(), name)
        package = (IOS / "Packages/IMCore/Package.swift").read_text(encoding="utf-8")
        self.assertIn('.copy("Fixtures")', package)

    def test_ui_assets_are_bundled_and_referenced_files_exist(self):
        resources = re.search(r"isa = PBXResourcesBuildPhase;.*?files = \((.*?)\);", self.project, re.S).group(1)
        for name in ["Assets.xcassets", "Legal"]:
            reference = re.search(r"([A-F0-9]{24})\s*(?:/\*.*?\*/\s*)?=\s*\{\s*isa = PBXFileReference;[^}]*path = " + re.escape(name) + r";", self.project)
            self.assertIsNotNone(reference, name)
            build = re.search(r"([A-F0-9]{24})\s*/\*.*?\*/\s*=\s*\{isa = PBXBuildFile; fileRef = " + reference.group(1), self.project)
            self.assertIsNotNone(build, name)
            self.assertIn(build.group(1), resources)
        catalog = IOS / "IMNative/Assets.xcassets"
        for contents in catalog.glob("*.imageset/Contents.json"):
            data = json.loads(contents.read_text(encoding="utf-8-sig"))
            for image in data["images"]:
                if "filename" in image:
                    self.assertTrue((contents.parent / image["filename"]).is_file(), str(contents))
        source = "\n".join(p.read_text(encoding="utf-8-sig") for p in (IOS / "IMNative").glob("*.swift"))
        names = set(re.findall(r'"(uni_[a-z0-9_]+)"', source)) - {"uni_tab_"}
        names |= {"uni_tab_" + tab + active for tab in ["contacts", "chat", "mine"] for active in ["", "_active"]}
        for name in names:
            self.assertTrue((catalog / (name + ".imageset/Contents.json")).is_file(), name)

    def test_privacy_manifest_exists_and_is_bundled(self):
        manifest = IOS / "IMNative/PrivacyInfo.xcprivacy"
        self.assertTrue(manifest.is_file(), str(manifest))
        with manifest.open("rb") as file:
            data = plistlib.load(file)
        accessed = data.get("NSPrivacyAccessedAPITypes", [])
        self.assertTrue(accessed)
        for entry in accessed:
            self.assertIn("NSPrivacyAccessedAPIType", entry)
            self.assertTrue(entry.get("NSPrivacyAccessedAPITypeReasons"))
        resources = re.search(r"isa = PBXResourcesBuildPhase;.*?files = \((.*?)\);", self.project, re.S).group(1)
        reference = re.search(
            r"([A-F0-9]{24})\s*(?:/\*.*?\*/\s*)?=\s*\{isa = PBXFileReference;[^}]*path = PrivacyInfo\.xcprivacy;",
            self.project,
        )
        self.assertIsNotNone(reference)
        build = re.search(
            r"([A-F0-9]{24})\s*/\*.*?\*/\s*=\s*\{isa = PBXBuildFile; fileRef = " + reference.group(1),
            self.project,
        )
        self.assertIsNotNone(build)
        self.assertIn(build.group(1), resources)

    def test_legal_documents_exist_and_webview_restricts_navigation(self):
        for name in ["agreement.html", "privacy.html"]:
            path = IOS / "IMNative/Legal" / name
            self.assertTrue(path.is_file(), str(path))
            self.assertGreater(path.stat().st_size, 100)
        source = (IOS / "IMNative/LegalViewController.swift").read_text(encoding="utf-8")
        self.assertIn("allowsContentJavaScript = false", source)
        self.assertIn("url.isFileURL", source)
        self.assertIn("decisionHandler(.cancel)", source)

    def test_release_guard_rejects_release_and_archive(self):
        # CocoaPods inserts its own shell phases; execute only the release guard.
        guard = re.search(
            r'isa = PBXShellScriptBuildPhase;(?:(?!\n\s*};).)*?'
            r'name = "Block unconfigured production release";(?:(?!\n\s*};).)*?'
            r'shellScript = ("(?:\\.|[^"\\])*");', self.project, re.S)
        self.assertIsNotNone(guard, "Release/Archive guard phase must exist")
        script = json.loads(guard.group(1))
        shell = "/bin/sh" if os.name != "nt" else r"C:\Program Files\Git\bin\bash.exe"
        if not Path(shell).is_file():
            self.skipTest("本机无可执行 POSIX shell；发布脚本运行待验证")
        beta = dict(
            SRCROOT=str(IOS),
            CONFIGURATION="TestFlight",
            ACTION="install",
            PRODUCT_BUNDLE_IDENTIFIER="com.ykl.yklapp.nativetest",
            DEVELOPMENT_TEAM="8A6G2VSXD4",
            PLATFORM_NAME="iphoneos",
            NATIVE_RELEASE_READY="",
            NATIVE_RELEASE_VERSION="",
            NATIVE_RELEASE_BUILD="",
            MARKETING_VERSION="0.3.0",
            CURRENT_PROJECT_VERSION="4",
            NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="",
            NATIVE_APPSTORE_URL="",
            NATIVE_TESTFLIGHT_URL="",
            NATIVE_UPDATE_MANIFEST_URL="",
            NATIVE_DISTRIBUTION_CHANNEL="",
            NATIVE_IOS_DOWNLOAD_PAGE_URL="",
        )
        production = dict(
            beta,
            CONFIGURATION="Release",
            PRODUCT_BUNDLE_IDENTIFIER="com.ykl.yklapp",
            NATIVE_RELEASE_READY="YES",
            NATIVE_RELEASE_VERSION="0.3.0",
            NATIVE_RELEASE_BUILD="4",
        )
        cases = [
            (dict(beta, CONFIGURATION="Debug", ACTION="build"), 0),
            (dict(production, ACTION="build"), 0),
            (dict(production, ACTION="install"), 0),
            (dict(beta, CONFIGURATION="Release", ACTION="build"), 1),
            (dict(beta, CONFIGURATION="Release"), 1),
            (dict(beta, CONFIGURATION="Debug"), 1),
            (beta, 0),
            (dict(production, PRODUCT_BUNDLE_IDENTIFIER="com.ykl.yklapp.nativetest"), 1),
            (dict(production, DEVELOPMENT_TEAM=""), 1),
            (dict(production, PLATFORM_NAME="iphonesimulator"), 1),
            (dict(production, NATIVE_RELEASE_READY="NO"), 1),
            (dict(production, NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="https://example.org/update.json"), 1),
            (dict(production, NATIVE_TESTFLIGHT_URL="https://testflight.apple.com/join/example"), 1),
            (dict(beta, NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="https://example.org/update.json"), 1),
            (dict(beta, NATIVE_APPSTORE_URL="https://apps.apple.com/app/id1"), 1),
            (dict(beta, NATIVE_UPDATE_MANIFEST_URL="https://example.org/update.json"), 1),
        ]
        external = dict(production, NATIVE_DISTRIBUTION_CHANNEL="external",
                        NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="https://example.org/native/update.json",
                        NATIVE_IOS_DOWNLOAD_PAGE_URL="https://example.org/app/")
        cases += [
            (external, 0),
            (dict(external, NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="https://example.org/update.json?channel=ios"), 0),
            (dict(external, NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="https:///update.json"), 1),
            (dict(external, NATIVE_IOS_DOWNLOAD_PAGE_URL="https:///"), 1),
            (dict(external, NATIVE_IOS_DOWNLOAD_PAGE_URL="https://user:password@example.org/app/"), 1),
            (dict(external, NATIVE_IOS_DOWNLOAD_PAGE_URL="https://example.org/app/#install"), 1),
            (dict(external, NATIVE_IOS_DOWNLOAD_PAGE_URL="https://example.org:bad/app/"), 1),
            (dict(external, NATIVE_RELEASE_READY="NO"), 1),
            (dict(external, PLATFORM_NAME="iphonesimulator"), 1),
            (dict(external, DEVELOPMENT_TEAM=""), 1),
            (dict(external, NATIVE_RELEASE_BUILD="3"), 1),
            (dict(external, NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL=""), 1),
            (dict(external, NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="http://example.org/update.json"), 1),
            (dict(external, NATIVE_IOS_DOWNLOAD_PAGE_URL=""), 1),
            (dict(external, NATIVE_TESTFLIGHT_URL="https://testflight.apple.com/join/example"), 1),
            (dict(production, NATIVE_IOS_DOWNLOAD_PAGE_URL="https://example.org/app/"), 1),
            (dict(beta, NATIVE_DISTRIBUTION_CHANNEL="external"), 1),
        ]
        for settings, expected in cases:
            with self.subTest(settings=settings):
                environment = dict(os.environ, **settings)
                result = subprocess.run([shell, "-c", script], env=environment, capture_output=True, text=True, timeout=10)
                self.assertEqual(result.returncode, expected, result.stdout + result.stderr)



if __name__ == "__main__":
    unittest.main(verbosity=2)
