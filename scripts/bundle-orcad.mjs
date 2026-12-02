#!/usr/bin/env node
/**
 * Stages zero-Electron `orcad/` AND its mandatory sibling `runtimes/node-<sha256>/`
 * into platform-separated MyGo resource directories:
 *   gorca/resources/darwin-arm64/{orcad,runtimes/node-<sha256>}
 *   gorca/resources/windows-amd64/{orcad,runtimes/node-<sha256>}
 *
 * Usage:
 *   node scripts/bundle-orcad.mjs --from-local ../orca-dacsang97/out [--platform darwin-arm64]
 *   node scripts/bundle-orcad.mjs --release <tag> --repo dacsang97/orca [--platform darwin-arm64]
 */
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import path from 'node:path'
import process from 'node:process'

const GORCA_ROOT = path.resolve(import.meta.dirname, '..')
const args = process.argv.slice(2)

function argValue(flag, fallback = '') {
  const idx = args.indexOf(flag)
  return idx >= 0 && args[idx + 1] ? args[idx + 1] : fallback
}

const hostPlatform = `${process.platform === 'win32' ? 'windows' : process.platform}-${process.arch === 'x64' ? 'amd64' : process.arch}`
const targetPlatform = argValue('--platform', hostPlatform)
const fromLocal = argValue('--from-local', '')
const releaseTag = argValue('--release', '')
const releaseRepo = argValue('--repo', 'dacsang97/orca')

if (!['darwin-arm64', 'windows-amd64'].includes(targetPlatform)) {
  console.error(`Unsupported target platform: ${targetPlatform} (expected darwin-arm64 or windows-amd64)`)
  process.exit(1)
}

const destRoot = path.join(GORCA_ROOT, 'resources', targetPlatform)
const destOrcad = path.join(destRoot, 'orcad')
const destRuntimes = path.join(destRoot, 'runtimes')

function sha256File(filePath) {
  const h = createHash('sha256')
  h.update(readFileSync(filePath))
  return h.digest('hex')
}

function stageFromDir(srcOutDir) {
  const srcOrcad = path.join(srcOutDir, 'orcad')
  if (!existsSync(path.join(srcOrcad, 'orcad.js'))) {
    throw new Error(`Missing ${path.join(srcOrcad, 'orcad.js')} — run pnpm run build:orcad first`)
  }
  rmSync(destRoot, { recursive: true, force: true })
  mkdirSync(destRoot, { recursive: true })

  console.log(`[bundle-orcad] Copying orcad/ -> ${destOrcad}`)
  cpSync(srcOrcad, destOrcad, { recursive: true })

  // Stage mandatory sibling runtimes/node-<sha256>/ so orcad never exits 78.
  const runtimeMarkerPath = path.join(srcOrcad, '.runtime-node')
  const expectedSha = existsSync(runtimeMarkerPath) ? readFileSync(runtimeMarkerPath, 'utf8').trim() : ''
  const srcRuntimes = path.join(srcOutDir, 'runtimes')
  if (existsSync(srcRuntimes)) {
    const dirs = readdirSync(srcRuntimes).filter((d) => d.startsWith('node-'))
    const chosen = expectedSha ? dirs.find((d) => d === `node-${expectedSha}`) : dirs[0]
    if (chosen) {
      const srcNodeDir = path.join(srcRuntimes, chosen)
      const dstNodeDir = path.join(destRuntimes, chosen)
      mkdirSync(destRuntimes, { recursive: true })
      console.log(`[bundle-orcad] Copying sibling runtime ${chosen} -> ${dstNodeDir}`)
      cpSync(srcNodeDir, dstNodeDir, { recursive: true })

      const binRel = targetPlatform.startsWith('windows') ? 'node.exe' : path.join('bin', 'node')
      const binPath = path.join(dstNodeDir, binRel)
      if (!existsSync(binPath)) {
        throw new Error(`Bundled Node executable missing at ${binPath}`)
      }
      const actualSha = sha256File(binPath)
      if (expectedSha && actualSha !== expectedSha) {
        throw new Error(`Node runtime SHA-256 mismatch: got ${actualSha}, want ${expectedSha}`)
      }
      console.log(`[bundle-orcad] Verified Node executable SHA-256: ${actualSha}`)
    } else {
      console.warn(`[bundle-orcad] WARNING: No node-${expectedSha || '*'} runtime directory found under ${srcRuntimes}`)
    }
  } else {
    console.warn(`[bundle-orcad] WARNING: Sibling runtimes/ directory not found at ${srcRuntimes}`)
  }

  const manifest = {
    platform: targetPlatform,
    orcadJsSha256: sha256File(path.join(destOrcad, 'orcad.js')),
    nodeRuntimeSha256: expectedSha || null,
    stagedAt: new Date().toISOString()
  }
  writeFileSync(path.join(destRoot, 'gorca-orcad-manifest.json'), JSON.stringify(manifest, null, 2) + '\n')
  console.log(`[bundle-orcad] Staged ${targetPlatform} successfully.`)
}

if (releaseTag) {
  const tmpDir = path.join(GORCA_ROOT, 'dist', `.tmp-release-${targetPlatform}`)
  rmSync(tmpDir, { recursive: true, force: true })
  mkdirSync(tmpDir, { recursive: true })
  const asset = `orcad-${targetPlatform}.tar.gz`
  console.log(`[bundle-orcad] Downloading ${asset} from ${releaseRepo}@${releaseTag}...`)
  execFileSync('gh', ['release', 'download', releaseTag, '--repo', releaseRepo, '--pattern', asset, '--pattern', 'SHA256SUMS.txt', '--dir', tmpDir], { stdio: 'inherit' })
  const sums = readFileSync(path.join(tmpDir, 'SHA256SUMS.txt'), 'utf8')
  const wantLine = sums.split('\n').find((l) => l.trim().endsWith(asset))
  if (!wantLine) {
    throw new Error(`Asset ${asset} missing from SHA256SUMS.txt`)
  }
  const wantSha = wantLine.trim().split(/\s+/)[0]
  const gotSha = sha256File(path.join(tmpDir, asset))
  if (gotSha !== wantSha) {
    throw new Error(`Release archive SHA-256 mismatch: got ${gotSha}, want ${wantSha}`)
  }
  execFileSync('tar', ['-xzf', path.join(tmpDir, asset), '-C', tmpDir], { stdio: 'inherit' })
  stageFromDir(tmpDir)
  rmSync(tmpDir, { recursive: true, force: true })
} else {
  const localDir = path.resolve(GORCA_ROOT, fromLocal || '../orca-dacsang97/out')
  stageFromDir(localDir)
}
