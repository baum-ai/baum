// electron-builder configuration for the desktop app's bundles. Run it only
// through scripts/bundle.sh, which stages the bundled baum in
// target/electron-stage/bin, sets the version and the release file names, and
// never signs or publishes. See "Releases" in README.md.
import { fileURLToPath } from "node:url";

const here = fileURLToPath(new URL(".", import.meta.url));

/** @type {import("electron-builder").Configuration} */
export default {
  appId: "com.usebaum.desktop",
  productName: "baum",
  copyright: "Copyright (c) 2026 Baum AI Ltd",
  // The package's metadata as the bundles show it (the deb needs a homepage
  // and a maintainer); bundle.sh adds the version.
  extraMetadata: {
    description: "Keep up with what your coding agents build",
    homepage: "https://usebaum.com",
    author: { name: "Baum AI Ltd" },
  },
  directories: {
    output: "target/electron-builder",
    // Not build/, which holds the bundled main process.
    buildResources: "macos",
  },
  files: ["build/*.cjs", "dist/**/*", "icons/icon.png", "icons/tray/*.png"],
  extraResources: [
    // The bundled baum, outside the asar archive so it can run:
    // bin/baum (bin/baum.exe on Windows), daemon.bundledCliPath.
    { from: "target/electron-stage/bin", to: "bin" },
    // The bundled language servers (scripts/language-servers.mjs), native
    // binaries the daemon starts for code intelligence:
    // language-servers/{tsgo,gopls,rust-analyzer,ty}[.exe], and the lib*.d.ts
    // files tsgo reads from beside itself.
    { from: "target/electron-stage/language-servers", to: "language-servers" },
    { from: "../LICENSE", to: "LICENSE" },
    { from: "THIRD_PARTY_NOTICES.txt", to: "THIRD_PARTY_NOTICES.txt" },
  ],
  // No native modules to rebuild.
  npmRebuild: false,
  // Electron's fuses, flipped in the packaged executable before it is
  // signed: it never runs as plain Node (ELECTRON_RUN_AS_NODE), ignores
  // NODE_OPTIONS and --inspect, loads its code only from app.asar, which it
  // validates where Electron can (macOS, Windows), and gives file:// pages no
  // extra privileges (the app serves its screens as app://). Another program
  // running as the user cannot turn the signed app into a Node runtime of
  // its own. The unpackaged app the checks and profiles run is plain
  // Electron, unchanged. bundle.sh reads the fuses back
  // (scripts/check-fuses.mjs).
  electronFuses: {
    runAsNode: false,
    enableNodeOptionsEnvironmentVariable: false,
    enableNodeCliInspectArguments: false,
    enableEmbeddedAsarIntegrityValidation: true,
    onlyLoadAppFromAsar: true,
    grantFileProtocolExtraPrivileges: false,
  },
  // electron-updater reads the update files these describe; the app sets the
  // URL per channel at run time. Nothing is ever published from here
  // (bundle.sh passes --publish never); the files are written beside the
  // bundles.
  publish: {
    provider: "generic",
    url: "https://github.com/baum-ai/baum/releases/latest/download/",
  },
  // The update files are latest*.yml for every version: a release candidate
  // (1.2.3-rc.1) reads them from its own channel's feed (updater.ts), not
  // from an rc-linux.yml electron-builder would otherwise name after the
  // pre-release.
  detectUpdateChannel: false,
  mac: {
    target: "dir",
    category: "public.app-category.developer-tools",
    icon: "icons/icon.icns",
    minimumSystemVersion: "12.0",
    // scripts/macos-finalize.sh signs the app, in a release job that builds
    // nothing.
    identity: null,
    hardenedRuntime: true,
    entitlements: "macos/entitlements.plist",
    entitlementsInherit: "macos/entitlements.plist",
    notarize: false,
    // The bundled baum and language servers are already universal (lipo), the
    // same files in both architectures' apps, so @electron/universal keeps
    // them as they are.
    x64ArchFiles: "Contents/Resources/{bin/baum,language-servers/{tsgo,gopls,rust-analyzer,ty}}",
    // On Linux and Windows Electron's licences come beside the executable;
    // on macOS electron-builder takes only Electron.app.
    extraResources: [
      // electron-updater names its download cache from
      // Resources/app-update.yml, which electron-builder writes only for its
      // dmg and zip targets; macos-finalize.sh makes those after signing.
      // The app sets the feed itself (updater.ts). The Linux bundles get the
      // same file from electron-builder.
      { from: "macos/app-update.yml", to: "app-update.yml" },
      { from: "node_modules/electron/dist/LICENSE", to: "LICENSE.electron.txt" },
      { from: "node_modules/electron/dist/LICENSES.chromium.html", to: "LICENSES.chromium.html" },
    ],
  },
  linux: {
    // Only Linux: electron-builder derives the macOS bundle's name from the
    // top-level executableName, so setting it there would name the app
    // baum-desktop.app. macOS keeps baum.app (Contents/MacOS/baum, helpers
    // "baum Helper*.app", so an update replaces the Tauri app's
    // /Applications/baum.app) and Windows gets baum.exe from productName. The
    // mac executable Contents/MacOS/baum is not the bundled CLI at
    // Contents/Resources/bin/baum, so the two names do not clash.
    executableName: "baum-desktop",
    category: "Development",
    icon: "icons/icon.png",
    synopsis: "Keep up with what your coding agents build",
    description: "Keep up with what your coding agents build",
    maintainer: "Baum AI Ltd",
    vendor: "Baum AI Ltd",
  },
  deb: {
    // /usr/bin/baum is the bundled baum, as the app's setup expects of the
    // deb ("Where the command goes" in README.md). The package owns the link,
    // so removing the package removes it.
    fpm: [`${here}target/electron-stage/deb/baum=/usr/bin/baum`],
  },
  win: {
    target: "nsis",
    icon: "icons/icon.ico",
  },
  nsis: {
    oneClick: true,
    perMachine: false,
    deleteAppDataOnUninstall: false,
    include: "windows/installer.nsh",
  },
};
