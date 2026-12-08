// Stages the language servers the desktop app bundles, for one target, in
// OUT (default target/electron-stage/language-servers), where
// electron-builder.mjs takes them to Resources/language-servers:
//
//   node scripts/language-servers.mjs TARGET [OUT]
//
// TARGET is a Rust target triple: aarch64-apple-darwin, x86_64-apple-darwin,
// universal-apple-darwin (lipo of the two, macOS only), aarch64-unknown-linux-gnu,
// x86_64-unknown-linux-gnu or x86_64-pc-windows-msvc. The versions, the
// download URLs and the SHA-256 of every downloaded file are pinned in
// language-servers.json; a file that does not match is refused. gopls is
// built from its pinned module version (CGO_ENABLED=0, cross-compiled), whose
// content hash the Go checksum database and the manifest both vouch for.
//
// Downloads and the gopls build are cached in LANGUAGE_SERVERS_CACHE
// (default target/language-servers-cache), keyed by version and target, so
// bundling again downloads and builds nothing. Needs only Node.js (no tar,
// unzip or gzip), plus the Go toolchain for gopls and lipo for the universal
// macOS target. See "Bundled language servers" in README.md.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { gunzipSync, inflateRawSync } from "node:zlib";

const desktopDir = resolve(import.meta.dirname, "..");
const manifest = JSON.parse(readFileSync(join(desktopDir, "language-servers.json"), "utf8"));

function fail(message) {
  process.stderr.write(`language-servers: ${message}\n`);
  process.exit(1);
}

const [target, outArg] = process.argv.slice(2);
if (!target) {
  process.stderr.write("usage: node scripts/language-servers.mjs TARGET [OUT]\n");
  process.exit(2);
}
const out = resolve(outArg ?? join(desktopDir, "target/electron-stage/language-servers"));
const cache = resolve(
  process.env.LANGUAGE_SERVERS_CACHE ?? join(desktopDir, "target/language-servers-cache"),
);

// Go's GOOS and GOARCH, and the executable suffix, for each target.
const goTargets = {
  "aarch64-apple-darwin": { goos: "darwin", goarch: "arm64", exe: "" },
  "x86_64-apple-darwin": { goos: "darwin", goarch: "amd64", exe: "" },
  "aarch64-unknown-linux-gnu": { goos: "linux", goarch: "arm64", exe: "" },
  "x86_64-unknown-linux-gnu": { goos: "linux", goarch: "amd64", exe: "" },
  "x86_64-pc-windows-msvc": { goos: "windows", goarch: "amd64", exe: ".exe" },
};

const sha256 = (buffer) => createHash("sha256").update(buffer).digest("hex");

/** Downloads the pinned asset into the cache (or reuses it) and returns its bytes. */
async function fetchAsset(name, asset) {
  const file = join(cache, "downloads", `${name}-${asset.sha256.slice(0, 16)}-${asset.url.split("/").at(-1)}`);
  if (existsSync(file)) {
    const bytes = readFileSync(file);
    if (sha256(bytes) === asset.sha256) return bytes;
    rmSync(file);
  }
  process.stdout.write(`language-servers: downloading ${asset.url}\n`);
  const response = await fetch(asset.url, { redirect: "follow" });
  if (!response.ok) fail(`${asset.url}: ${response.status} ${response.statusText}`);
  const bytes = Buffer.from(await response.arrayBuffer());
  const actual = sha256(bytes);
  if (actual !== asset.sha256) {
    fail(`${asset.url} has SHA-256 ${actual}, but language-servers.json pins ${asset.sha256}`);
  }
  mkdirSync(join(cache, "downloads"), { recursive: true });
  const partial = `${file}.${process.pid}`;
  writeFileSync(partial, bytes);
  renameSync(partial, file);
  return bytes;
}

/** The regular files of a (gzipped) tar archive: Map of path to bytes. */
function untar(bytes) {
  const tar = gunzipSync(bytes);
  const files = new Map();
  let offset = 0;
  let longName = null;
  while (offset + 512 <= tar.length && tar[offset] !== 0) {
    const header = tar.subarray(offset, offset + 512);
    const text = (from, length) => header.toString("utf8", from, from + length).replace(/\0.*$/s, "");
    let path = text(0, 100);
    const prefix = text(345, 155);
    if (prefix) path = `${prefix}/${path}`;
    const size = Number.parseInt(text(124, 12).trim() || "0", 8);
    const type = String.fromCharCode(header[156] || 48);
    const body = tar.subarray(offset + 512, offset + 512 + size);
    offset += 512 + Math.ceil(size / 512) * 512;
    if (type === "L") {
      longName = body.toString("utf8").replace(/\0.*$/s, "");
      continue;
    }
    if (longName) {
      path = longName;
      longName = null;
    }
    if (type === "0" || type === "\0") files.set(path, Buffer.from(body));
  }
  return files;
}

/** The files of a zip archive: Map of path to bytes. */
function unzip(bytes) {
  let end = bytes.length - 22;
  while (end >= 0 && bytes.readUInt32LE(end) !== 0x06054b50) end--;
  if (end < 0) fail("not a zip archive");
  const count = bytes.readUInt16LE(end + 10);
  let entry = bytes.readUInt32LE(end + 16);
  const files = new Map();
  for (let i = 0; i < count; i++) {
    if (bytes.readUInt32LE(entry) !== 0x02014b50) fail("corrupt zip directory");
    const method = bytes.readUInt16LE(entry + 10);
    const compressed = bytes.readUInt32LE(entry + 20);
    const nameLength = bytes.readUInt16LE(entry + 28);
    const extraLength = bytes.readUInt16LE(entry + 30);
    const commentLength = bytes.readUInt16LE(entry + 32);
    const local = bytes.readUInt32LE(entry + 42);
    const name = bytes.toString("utf8", entry + 46, entry + 46 + nameLength);
    entry += 46 + nameLength + extraLength + commentLength;
    if (name.endsWith("/")) continue;
    const dataStart = local + 30 + bytes.readUInt16LE(local + 26) + bytes.readUInt16LE(local + 28);
    const data = bytes.subarray(dataStart, dataStart + compressed);
    if (method === 0) files.set(name, Buffer.from(data));
    else if (method === 8) files.set(name, inflateRawSync(data));
    else fail(`zip entry ${name} uses compression method ${method}`);
  }
  return files;
}

function need(files, path, what) {
  const bytes = files.get(path);
  if (!bytes) fail(`${what} has no ${path}`);
  return bytes;
}

function write(dir, name, bytes, executable) {
  const file = join(dir, name);
  writeFileSync(file, bytes);
  chmodSync(file, executable ? 0o755 : 0o644);
}

/** tsgo: the typescript package's native binary (lib/tsc, named tsgo here)
 * and the lib*.d.ts files it reads from its own directory. */
async function stageTsgo(triple, dir) {
  const asset = manifest.tsgo.assets[triple];
  if (!asset) fail(`tsgo has no asset for ${triple}`);
  const files = untar(await fetchAsset("tsgo", asset));
  const exe = goTargets[triple].exe;
  write(dir, `tsgo${exe}`, need(files, `package/lib/tsc${exe}`, "the typescript package"), true);
  let libs = 0;
  for (const [path, bytes] of files) {
    const match = /^package\/lib\/(lib(?:\..*)?\.d\.ts)$/.exec(path);
    if (match) {
      write(dir, match[1], bytes, false);
      libs++;
    }
  }
  if (libs === 0 || !files.has("package/lib/lib.d.ts")) fail("the typescript package has no lib.d.ts");
}

async function stageRustAnalyzer(triple, dir) {
  const asset = manifest["rust-analyzer"].assets[triple];
  if (!asset) fail(`rust-analyzer has no asset for ${triple}`);
  const bytes = await fetchAsset("rust-analyzer", asset);
  if (goTargets[triple].exe) {
    write(dir, "rust-analyzer.exe", need(unzip(bytes), "rust-analyzer.exe", "the rust-analyzer zip"), true);
  } else {
    write(dir, "rust-analyzer", gunzipSync(bytes), true);
  }
}

async function stageTy(triple, dir) {
  const asset = manifest.ty.assets[triple];
  if (!asset) fail(`ty has no asset for ${triple}`);
  const bytes = await fetchAsset("ty", asset);
  if (goTargets[triple].exe) {
    write(dir, "ty.exe", need(unzip(bytes), "ty.exe", "the ty zip"), true);
  } else {
    write(dir, "ty", need(untar(bytes), `ty-${triple}/ty`, "the ty archive"), true);
  }
}

/** gopls, built from the pinned module without cgo. The module's content
 * hash must be the pinned one (the Go checksum database vouches for it too). */
async function stageGopls(triple, dir) {
  const { goos, goarch, exe } = goTargets[triple];
  const gopls = manifest.gopls;
  const cached = join(cache, "gopls", `gopls-${gopls.version}-${goos}-${goarch}${exe}`);
  if (!existsSync(cached)) {
    // gopls needs a newer Go than the one that builds baum, so it is built
    // with the toolchain the manifest names, whatever Go is installed: the go
    // command fetches that release when it is not the local one and checks it
    // against the Go checksum database.
    const env = {
      ...process.env,
      CGO_ENABLED: "0",
      GOOS: goos,
      GOARCH: goarch,
      GOTOOLCHAIN: gopls.toolchain,
    };
    const download = JSON.parse(
      execFileSync("go", ["mod", "download", "-json", `${gopls.module}@${gopls.version}`], {
        env: { ...env, GOOS: undefined, GOARCH: undefined },
        encoding: "utf8",
        stdio: ["ignore", "pipe", "inherit"],
      }),
    );
    if (download.Sum !== gopls.moduleSum) {
      fail(`${gopls.module}@${gopls.version} has hash ${download.Sum}, but language-servers.json pins ${gopls.moduleSum}`);
    }
    process.stdout.write(`language-servers: building gopls ${gopls.version} for ${goos}/${goarch}\n`);
    const work = mkdtempSync(join(tmpdir(), "gopls-"));
    try {
      // go install refuses GOBIN when cross-compiling, so it gets a GOPATH of
      // its own and puts the binary in bin/ (bin/GOOS_GOARCH/ when cross-compiling),
      // while the module cache stays where it is.
      const modcache = execFileSync("go", ["env", "GOMODCACHE"], {
        encoding: "utf8",
        env: { ...env, GOOS: undefined, GOARCH: undefined },
      }).trim();
      execFileSync("go", ["install", "-trimpath", `${gopls.module}@${gopls.version}`], {
        env: { ...env, GOPATH: work, GOBIN: "", GOMODCACHE: modcache },
        stdio: ["ignore", "inherit", "inherit"],
      });
      const built = [join(work, "bin", `gopls${exe}`), join(work, "bin", `${goos}_${goarch}`, `gopls${exe}`)].find(existsSync);
      if (!built) fail("go install did not produce gopls");
      mkdirSync(join(cache, "gopls"), { recursive: true });
      copyFileSync(built, `${cached}.${process.pid}`);
      renameSync(`${cached}.${process.pid}`, cached);
    } finally {
      rmSync(work, { recursive: true, force: true });
    }
  }
  write(dir, `gopls${exe}`, readFileSync(cached), true);
}

async function stage(triple, dir) {
  mkdirSync(dir, { recursive: true });
  await stageTsgo(triple, dir);
  await stageGopls(triple, dir);
  await stageRustAnalyzer(triple, dir);
  await stageTy(triple, dir);
}

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
if (target === "universal-apple-darwin") {
  const work = mkdtempSync(join(tmpdir(), "language-servers-"));
  try {
    const arm = join(work, "arm64");
    const intel = join(work, "x86_64");
    await stage("aarch64-apple-darwin", arm);
    await stage("x86_64-apple-darwin", intel);
    for (const binary of ["tsgo", "gopls", "rust-analyzer", "ty"]) {
      execFileSync("lipo", ["-create", "-output", join(out, binary), join(arm, binary), join(intel, binary)]);
      chmodSync(join(out, binary), 0o755);
      for (const arch of ["arm64", "x86_64"]) {
        execFileSync("lipo", [join(out, binary), "-verify_arch", arch]);
      }
    }
    // The lib*.d.ts files are the same in both.
    for (const file of readdirSync(arm)) {
      if (file.endsWith(".d.ts")) copyFileSync(join(arm, file), join(out, file));
    }
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
} else if (goTargets[target]) {
  await stage(target, out);
} else {
  fail(`unsupported target ${target}`);
}
process.stdout.write(`language-servers: ${target} staged in ${out}\n`);
