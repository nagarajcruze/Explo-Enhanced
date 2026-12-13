/**
 * Upgrades.jsx
 *
 * Dashboard of the songs Explo downloaded: Navidrome plays and stars, which ones are ready for a
 * lossless upgrade, what was upgraded or failed, and a quality check of FLACs in any folder. Data
 * comes from upgrades.json and quality.json, which explo runs write; the buttons start those runs
 * (output on the Home tab). The tiles pick the view; Overview is the default.
 */

import { useState, useEffect, useCallback } from 'react'
import { fetchUpgrades, fetchQuality, setNeverUpgrade, startUpgradeRun, fetchRunStatus } from '../lib/api'
import { Button, SectionLabel } from './ui/common'
import { DirInput } from './ui/DirInput'

const STATUS = {
  eligible: { label: 'Ready', cls: 'text-accent', hint: 'Played or starred enough: upgraded on the next upgrade run' },
  waiting: { label: 'Waiting', cls: 'text-muted', hint: 'Not played enough yet' },
  failed: { label: 'Failed', cls: 'text-danger', hint: 'The last try failed; tried again after a week' },
  never: { label: 'Never', cls: 'text-muted', hint: 'You excluded it' },
  lossless: { label: 'Lossless', cls: 'text-muted', hint: 'Already lossless (FLAC): nothing to upgrade' },
  'no-album': { label: 'Video (no album)', cls: 'text-muted', hint: 'A kept video: add its album to make it upgradable' },
  'not-in-library': { label: 'Not found in Navidrome', cls: 'text-muted', hint: 'Not scanned yet, or its tags differ in Navidrome' },
  ambiguous: { label: 'Several matches', cls: 'text-muted', hint: 'More than one Navidrome song fits: turn on "Report Real Path"' },
}
const CAN_UPGRADE = new Set(['eligible', 'waiting', 'failed', 'never'])
// Song filters: plays and stars first, then the statuses.
const FILTERS = [
  ['all', 'All', () => true],
  ['played', 'Played', s => s.plays > 0],
  ['starred', 'Starred', s => s.starred],
  ...Object.entries(STATUS).map(([k, v]) => [k, v.label, s => s.status === k]),
]
const RETRY_DAYS = 7

const fmtDate = s => (s ? new Date(s).toLocaleString() : '')
const fmtDay = s => (s ? new Date(s).toLocaleDateString() : '')
const isSet = s => s && !s.startsWith('0001')

// Tiles pick the view. Overview shows a word instead of a number.
function Tile({ label, value, active, onClick, danger }) {
  return (
    <button onClick={onClick} aria-pressed={active}
      className={`text-left bg-transparent rounded-[6px] px-4 py-3 cursor-pointer border transition-colors ${active ? 'border-accent' : 'border-ui-border hover:border-white/40'}`}>
      <div className={`text-[24px] leading-none font-semibold tabular-nums ${danger ? 'text-danger' : 'text-white'}`}>{value ?? label}</div>
      <div className="text-[11px] text-muted uppercase tracking-[1px] mt-2">{value === undefined ? ' ' : label}</div>
    </button>
  )
}

// Paged shows a long list a page at a time. Remount it (key) to go back to page 1.
function Paged({ items, children }) {
  const [size, setSize] = useState(50)
  const [page, setPage] = useState(0)
  const last = Math.max(0, Math.ceil(items.length / size) - 1)
  const p = Math.min(page, last)
  const rows = items.slice(p * size, (p + 1) * size)
  const arrow = 'bg-transparent border border-ui-border text-white rounded-[4px] px-2 cursor-pointer disabled:opacity-30 disabled:cursor-not-allowed'
  return (
    <>
      {children(rows)}
      {items.length > 25 && (
        <div className="flex items-center justify-end gap-4 mt-3 text-[12px] text-muted flex-wrap">
          <span>Rows{' '}
            {[25, 50, 100].map(n => (
              <button key={n} onClick={() => { setSize(n); setPage(0) }}
                className={`bg-transparent border-none cursor-pointer px-1 ${n === size ? 'text-white underline' : 'text-muted hover:text-white'}`}>{n}</button>
            ))}
          </span>
          <span className="flex items-center gap-2">
            <button className={arrow} disabled={p === 0} onClick={() => setPage(p - 1)} aria-label="Previous page">‹</button>
            <span className="tabular-nums">{p * size + 1}–{Math.min(items.length, (p + 1) * size)} of {items.length}</span>
            <button className={arrow} disabled={p === last} onClick={() => setPage(p + 1)} aria-label="Next page">›</button>
          </span>
        </div>
      )}
    </>
  )
}

const linkBtn = 'bg-transparent border-none text-muted hover:text-white cursor-pointer p-0 text-[11px] disabled:opacity-40'

function SongActions({ s, running, run, toggleNever, upgradeLabel = 'Upgrade now' }) {
  if (!CAN_UPGRADE.has(s.status)) return null
  return (
    <span className="flex gap-3 justify-end">
      <button disabled={running} onClick={() => run('file', s.path)} className={linkBtn}>{upgradeLabel}</button>
      <button onClick={() => toggleNever(s.path, s.status !== 'never')} className={linkBtn}>{s.status === 'never' ? 'Allow' : 'Never'}</button>
    </span>
  )
}

function SongTitle({ s }) {
  return (
    <td className="py-1.5 pr-3 max-w-[260px]" title={s.path}>
      <div className="text-white truncate">{s.starred && <span aria-label="starred">★ </span>}{s.title || s.path}</div>
      <div className="text-muted truncate">{s.artist}</div>
    </td>
  )
}

function Th({ children, right }) {
  return <th className={`font-normal py-1.5 pr-3 ${right ? 'text-right' : ''}`}>{children}</th>
}

function SongTable({ songs, ...actions }) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-[12px] border-collapse">
        <thead><tr className="text-muted text-left"><Th>Song</Th><Th>Album</Th><Th>Format</Th><Th right>Plays</Th><Th>Status</Th><th /></tr></thead>
        <tbody>
          {songs.map(s => {
            const st = STATUS[s.status] || { label: s.status, cls: 'text-muted' }
            return (
              <tr key={s.path} className="border-t border-ui-border align-top">
                <SongTitle s={s} />
                <td className="py-1.5 pr-3 text-muted max-w-[180px] truncate">{s.album || '[Unknown Album]'}</td>
                <td className="py-1.5 pr-3 text-muted whitespace-nowrap">{s.format}{s.bitRate ? ` ${s.bitRate}k` : ''}</td>
                <td className="py-1.5 pr-3 text-white text-right tabular-nums">{s.plays}</td>
                <td className={`py-1.5 pr-3 ${st.cls}`} title={s.note || st.hint}>{st.label}</td>
                <td className="py-1.5 whitespace-nowrap text-right"><SongActions s={s} {...actions} /></td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

// Ranked bars, most played first, one hue on one baseline.
function TopPlayed({ songs }) {
  const top = songs.filter(s => s.plays > 0).sort((a, b) => b.plays - a.plays).slice(0, 10)
  if (top.length === 0) return <p className="text-[12px] text-muted">No plays yet.</p>
  const max = top[0].plays
  return (
    <div className="flex flex-col gap-[2px]">
      {top.map(s => (
        <div key={s.path} className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)_3rem] items-center gap-3 py-1 hover:bg-white/5 rounded-[4px] px-1"
          title={`${s.title} — ${s.artist}\n${s.album || '[Unknown Album]'}\n${s.plays} plays${s.starred ? ', starred' : ''}`}>
          <div className="text-[12px] text-white truncate">{s.title} <span className="text-muted">· {s.artist}</span></div>
          <div className="h-[8px]">
            <div className="h-full bg-accent rounded-r-[4px]" style={{ width: `${Math.max(2, (s.plays / max) * 100)}%` }} />
          </div>
          <div className="text-[12px] text-white text-right tabular-nums">{s.plays}</div>
        </div>
      ))}
    </div>
  )
}

function History({ items }) {
  return (
    <div className="flex flex-col">
      {items.map(h => (
        <div key={h.from + h.at} className="border-t border-ui-border py-2 text-[12px]">
          <div className="text-white">{h.title} <span className="text-muted">· {h.artist} · {h.plays} plays · {fmtDate(h.at)}</span></div>
          <div className="text-muted break-all">{h.from} → {h.to}</div>
          {h.note && <div className="text-muted">{h.note}</div>}
        </div>
      ))}
    </div>
  )
}

function Overview({ songs, history, showUpgraded, ...actions }) {
  const ready = songs.filter(s => s.status === 'eligible').sort((a, b) => (b.starred - a.starred) || (b.plays - a.plays))
  return (
    <>
      <div>
        <SectionLabel>Ready to upgrade ({ready.length})</SectionLabel>
        {ready.length === 0
          ? <p className="text-[12px] text-muted">Nothing ready. Songs become ready at enough plays (UPGRADE_MIN_PLAYS) or a star.</p>
          : <SongTable songs={ready} {...actions} />}
      </div>
      <div>
        <SectionLabel>Most played</SectionLabel>
        <TopPlayed songs={songs} />
      </div>
      <div>
        <div className="flex items-baseline justify-between">
          <SectionLabel>Recently upgraded</SectionLabel>
          {history.length > 3 && <button onClick={showUpgraded} className={linkBtn}>Show all →</button>}
        </div>
        {history.length === 0 ? <p className="text-[12px] text-muted">Nothing upgraded yet.</p> : <History items={history.slice(0, 3)} />}
      </div>
    </>
  )
}

function Songs({ songs, ...actions }) {
  const [filter, setFilter] = useState('all')
  const test = (FILTERS.find(([k]) => k === filter) || FILTERS[0])[2]
  const shown = songs.filter(test)
  return (
    <div>
      <div className="flex gap-1.5 flex-wrap mb-3">
        {FILTERS.map(([k, label, f]) => {
          const n = songs.filter(f).length
          if (n === 0 && k !== 'all') return null
          return (
            <button key={k} onClick={() => setFilter(k)}
              className={`text-[11px] px-2.5 py-1 rounded-full border cursor-pointer bg-transparent ${filter === k ? 'border-accent text-white' : 'border-ui-border text-muted hover:text-white'}`}>
              {label} {n}
            </button>
          )
        })}
      </div>
      {shown.length === 0 ? <p className="text-[12px] text-muted">Nothing here.</p>
        : <Paged key={filter} items={shown}>{rows => <SongTable songs={rows} {...actions} />}</Paged>}
    </div>
  )
}

function Failed({ songs, failures, ...actions }) {
  const failed = songs.filter(s => s.status === 'failed')
  if (failed.length === 0) return <p className="text-[12px] text-muted">No failed upgrades.</p>
  return (
    <Paged items={failed}>{rows => (
      <div className="overflow-x-auto">
        <table className="w-full text-[12px] border-collapse">
          <thead><tr className="text-muted text-left"><Th>Song</Th><Th>Failed on</Th><Th>Why</Th><th /></tr></thead>
          <tbody>
            {rows.map(s => {
              const at = failures[s.path]?.at
              const retry = at ? new Date(new Date(at).getTime() + RETRY_DAYS * 864e5) : null
              return (
                <tr key={s.path} className="border-t border-ui-border align-top">
                  <SongTitle s={s} />
                  <td className="py-1.5 pr-3 text-muted whitespace-nowrap" title={retry ? `Tried again automatically from ${retry.toLocaleDateString()}` : ''}>{fmtDay(at)}</td>
                  <td className="py-1.5 pr-3 text-muted">{s.note}</td>
                  <td className="py-1.5 whitespace-nowrap text-right"><SongActions s={s} upgradeLabel="Retry now" {...actions} /></td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    )}</Paged>
  )
}

const VERDICT = {
  real: { label: 'Real CD quality', cls: 'text-muted' },
  lossy: { label: 'Made from lossy', cls: 'text-danger', hint: 'Made from an MP3, AAC or Opus: the sound stops sharply below 21 kHz' },
  'below-cd': { label: 'Below CD quality', cls: 'text-danger', hint: 'Under 16-bit or 44.1 kHz' },
  unreadable: { label: 'Unreadable', cls: 'text-muted', hint: 'ffmpeg could not read it as FLAC' },
}

// The FLACs in a folder you choose, checked for real CD quality. Read only: nothing is changed.
function Quality({ quality, running, run }) {
  const [folder, setFolder] = useState(quality.folder || '')
  const counts = quality.counts || {}
  const total = Object.values(counts).reduce((a, b) => a + b, 0)
  const problems = quality.problems || []
  return (
    <div>
      <SectionLabel>Quality check</SectionLabel>
      <p className="text-[12px] text-muted mb-3">
        Checks every FLAC in a folder and its subfolders: is it at least 16-bit/44.1 kHz, and not made from an MP3, AAC or Opus?
        Use the folder as Explo sees it (inside Docker, the mounted path). Files checked before and unchanged are skipped.
      </p>
      <div className="flex gap-2 items-start flex-wrap">
        <div className="flex-1 min-w-[240px]"><DirInput value={folder} onChange={setFolder} placeholder="/music/Anirudh Ravichander" /></div>
        <Button disabled={running || !folder.startsWith('/')} onClick={() => run('quality', '', folder)}>Check</Button>
      </div>
      {isSet(quality.updated) && (
        <>
          <p className="text-[12px] text-muted mt-3">
            Last checked {quality.folder} on {fmtDate(quality.updated)} · {total} FLACs:{' '}
            {Object.entries(VERDICT).map(([k, v]) => `${counts[k] || 0} ${v.label.toLowerCase()}`).join(' · ')}
          </p>
          {problems.length === 0 ? <p className="text-[12px] text-muted mt-3">Every FLAC checked is real CD quality.</p> : (
            <div className="mt-3">
              <Paged items={problems}>{rows => (
                <div className="overflow-x-auto">
                  <table className="w-full text-[12px] border-collapse">
                    <thead><tr className="text-muted text-left"><Th>File</Th><Th>Verdict</Th><Th>Format</Th><Th>Why</Th></tr></thead>
                    <tbody>
                      {rows.map(q => {
                        const v = VERDICT[q.verdict] || { label: q.verdict, cls: 'text-muted' }
                        const slash = q.path.lastIndexOf('/')
                        return (
                          <tr key={q.path} className="border-t border-ui-border align-top">
                            <td className="py-1.5 pr-3 max-w-[320px]" title={q.path}>
                              <div className="text-white truncate">{q.path.slice(slash + 1)}</div>
                              <div className="text-muted truncate">{q.path.slice(0, slash)}</div>
                            </td>
                            <td className={`py-1.5 pr-3 whitespace-nowrap ${v.cls}`} title={v.hint}>{v.label}</td>
                            <td className="py-1.5 pr-3 text-muted whitespace-nowrap">{q.sampleRate ? `${q.bitDepth}-bit/${q.sampleRate / 1000} kHz` : ''}</td>
                            <td className="py-1.5 text-muted">{q.note}</td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              )}</Paged>
            </div>
          )}
        </>
      )}
    </div>
  )
}

export default function UpgradesSection() {
  const [data, setData] = useState(null)
  const [quality, setQuality] = useState(null)
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [running, setRunning] = useState(false)
  const [view, setView] = useState('overview')

  const load = useCallback(() => {
    fetchUpgrades().then(setData).catch(e => setError(e.message))
    fetchQuality().then(setQuality).catch(e => setError(e.message))
  }, [])
  useEffect(() => { load() }, [load])

  // While a run goes, check every few seconds; reload when it ends.
  useEffect(() => {
    if (!running) return
    const id = setInterval(() => {
      fetchRunStatus().then(st => {
        if (!st.running) {
          setRunning(false)
          setMessage(st.exit_code ? 'The run failed: see the Logs tab.' : 'Done.')
          load()
        }
      })
    }, 3000)
    return () => clearInterval(id)
  }, [running, load])

  const run = (mode, path, folder) => {
    setMessage('')
    startUpgradeRun(mode, path, folder)
      .then(() => { setRunning(true); setMessage('Running… live output is on the Home tab.') })
      .catch(e => setMessage(e.conflict ? 'Another run is in progress; try again when it ends.' : e.message))
  }

  const toggleNever = (path, never) => setNeverUpgrade(path, never).then(load).catch(e => setMessage(e.message))

  if (error) return <p className="mt-6 text-[12px] text-danger">{error}</p>
  if (!data || !quality) return <p className="mt-6 text-[12px] text-muted">Loading…</p>

  const never = new Set(data.never)
  const songs = (data.state.songs || []).map(s =>
    never.has(s.path) && CAN_UPGRADE.has(s.status) ? { ...s, status: 'never' } : s)
  const history = [...(data.state.history || [])].reverse()
  const failedCount = songs.filter(s => s.status === 'failed').length
  const readyCount = songs.filter(s => s.status === 'eligible').length
  const actions = { running, run, toggleNever }
  // Clicking the open tile again goes back to the Overview.
  const tile = v => () => setView(view === v ? 'overview' : v)

  return (
    <div className="mt-6 flex flex-col gap-8">
      <div>
        <div className="flex items-center justify-between gap-4 flex-wrap">
          <div>
            <SectionLabel className="">Explo songs</SectionLabel>
            <div className="text-[12px] text-muted mt-1">
              {isSet(data.state.updated) ? `Stats from ${fmtDate(data.state.updated)}` : 'No stats yet: refresh them to see your plays.'}
            </div>
          </div>
          <div className="flex gap-2 flex-wrap">
            <Button onClick={() => setView('quality')} className={view === 'quality' ? 'border-accent!' : ''} aria-pressed={view === 'quality'}
              title="Check the FLACs in any folder for real CD quality">Quality check</Button>
            <Button disabled={running} onClick={() => run('stats')}>Refresh stats</Button>
            <Button disabled={running || readyCount === 0} onClick={() => run('run')}
              title="Upgrade the ready songs now (at most UPGRADE_MAX_PER_RUN)">Upgrade ready songs</Button>
          </div>
        </div>
        {message && <p className="text-[12px] text-muted mt-3">{message}</p>}
      </div>

      <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
        <Tile label="Overview" active={view === 'overview'} onClick={() => setView('overview')} />
        <Tile label="Songs" value={songs.length} active={view === 'songs'} onClick={tile('songs')} />
        <Tile label="Upgraded" value={history.length} active={view === 'upgraded'} onClick={tile('upgraded')} />
        {failedCount > 0 && <Tile label="Failed" value={failedCount} danger active={view === 'failed'} onClick={tile('failed')} />}
      </div>

      {/* keyed by view so each tile switch replays the fade, like the playlist page */}
      <div key={view} className="animate-fade-up flex flex-col gap-8">
        {view === 'overview' && <Overview songs={songs} history={history} showUpgraded={() => setView('upgraded')} {...actions} />}
        {view === 'songs' && <Songs songs={songs} {...actions} />}
        {view === 'upgraded' && (
          <div>
            <SectionLabel>Upgraded</SectionLabel>
            {history.length === 0 ? <p className="text-[12px] text-muted">Nothing upgraded yet.</p>
              : <Paged items={history}>{rows => <History items={rows} />}</Paged>}
          </div>
        )}
        {view === 'failed' && <Failed songs={songs} failures={data.state.failures || {}} {...actions} />}
        {view === 'quality' && <Quality quality={quality} {...actions} />}
      </div>
    </div>
  )
}
