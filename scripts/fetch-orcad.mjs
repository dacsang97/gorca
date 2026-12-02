#!/usr/bin/env node
// Fetches prebuilt zero-Electron orcad + pinned Node runtime from GitHub Releases
// of dacsang97/orca, verifies SHA-256 against SHA256SUMS.txt, and stages into
// ./resources/<platform>/ (orcad/ + runtimes/).
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { createWriteStream, existsSync, mkdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { Readable } from 'node:stream'
import { pipeline } from 'node:stream/promises'

const args = process.argv.slice(2)
function flag(name, fallback) {
  const i = args.indexOf(name)
  return i >= 0 && args[i + 1] ? args[i + 1] : fallback
}

const defaultPlatform =
  process.platform === 'win32'
    ? `windows-${process.arch === 'x64' ? 'amd64' : process.arch}`
    : `${process.platform}-${process.arch === 'x64' ? 'amd64' : process.arch}`

const platform = flag('--platform', defaultPlatform)
const repo = flag('--repo', process.env.GORCA_ORCAD_RELEASE_REPO || 'dacsang97/orca')
const tag = flag('--tag', process.env.GORCA_ORCAD_RELEASE_TAG || 'orcad-v1.4.214-gorca.2')
const outDir = resolve(flag('--out', join(import.meta.dirname, '..', 'resources', platform)))

const ext = platform.startsWith('windows-') ? 'zip' : 'tar.gz'
const assetName = `orcad-${platform}.${ext}`
const baseUrl =
  tag === 'latest'
    ? `https://github.com/${repo}/releases/latest/download`
    : `https://github.com/${repo}/releases/download/${tag}`

async function downloadText(url) {
  const res = await fetch(url, { headers: { 'User-Agent': 'gorca-fetch-orcad/1.0' } })
  if (!res.ok) throw new Error(`HTTP ${res.status} fetching ${url}`)
  return await res.text()
}

async function downloadFileWithSha256(url, destPath) {
  const res = await fetch(url, { headers: { 'User-Agent': 'gorca-fetch-orcad/1.0' } })
  if (!res.ok || !res.body) throw new Error(`HTTP ${res.status} downloading ${url}`)
  const hash = createHash('sha256')
  const fileStream = createWriteStream(destPath)
  const bodyStream = Readable.fromWeb(res.body)
  bodyStream.on('data', (chunk) => hash.update(chunk))
  await pipeline(bodyStream, fileStream)
  return hash.digest('hex')
}

async function main() {
  console.log(`[fetch-orcad] repo=${repo} tag=${tag} asset=${assetName}`)
  const sumsText = await downloadText(`${baseUrl}/SHA256SUMS.txt`)
  let expectedSha = null
  for (const line of sumsText.split(/\r?\n/)) {
    const parts = line.trim().split(/\s+/)
    if (parts.length >= 2 && parts[1].replace(/^\*/, '') === assetName) {
      expectedSha = parts[0].toLowerCase()
      break
    }
  }
  if (!expectedSha || expectedSha.length !== 64) {
    throw new Error(`SHA256SUMS.txt does not contain an entry for ${assetName}`)
  }

  const tmpArchive = join(tmpdir(), `${assetName}-${Date.now()}`)
  try {
    console.log(`[fetch-orcad] downloading ${baseUrl}/${assetName}`)
    const actualSha = await downloadFileWithSha256(`${baseUrl}/${assetName}`, tmpArchive)
    if (actualSha !== expectedSha) {
      throw new Error(`SHA-256 mismatch for ${assetName}: got ${actualSha}, expected ${expectedSha}`)
    }
    console.log(`[fetch-orcad] verified SHA-256 ${actualSha.slice(0, 12)}...`)

    if (existsSync(outDir)) rmSync(outDir, { recursive: true, force: true })
    mkdirSync(outDir, { recursive: true })

    if (ext === 'tar.gz') {
      execFileSync('tar', ['-xzf', tmpArchive, '-C', outDir], { stdio: 'inherit' })
    } else {
      execFileSync('tar', ['-xf', tmpArchive, '-C', outDir], { stdio: 'inherit' })
    }
    console.log(`[fetch-orcad] staged ${outDir}`)
  } finally {
    rmSync(tmpArchive, { force: true })
  }
}

await main()
