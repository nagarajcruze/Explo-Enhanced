/**
 * Upgrades.jsx
 *
 * Dashboard of the songs Explo downloaded: Navidrome plays and stars, which ones are ready for a
 * lossless upgrade, and what was upgraded. Data comes from upgrades.json, which explo writes on
 * every --upgrade-stats / --upgrade run; the buttons start those runs (output on the Home tab).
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
  lossless: { label: 'Lossless', cls: 'text-muted', hint: 'Already FLAC' },
  'no-album': { label: 'No album', cls: 'text-muted', hint: 'A kept video: no release to upgrade to' },
  'not-in-library': { label: 'Not in library', cls: 'text-muted', hint: 'Navidrome has no song that is certainly this file' },
  ambiguous: { label: 'Unclear', cls: 'text-muted', hint: 'Several library songs fit this file' },
}
const CAN_UPGRADE = new Set(['eligible', 'waiting', 'failed', 'never'])
const FILTERS = ['all', 'eligible', 'waiting', 'failed', 'never', 'lossless', 'no-album', 'not-in-library', 'ambiguous']

const fmtDate = s => (s ? new Date(s).toLocaleString() : '')

const VERDICT = {
  real: { label: 'Real CD quality', cls: 'text-muted' },
  lossy: { label: 'Made from lossy', cls: 'text-danger', hint: 'Made from an MP3, AAC or Opus: the sound stops sharply below 21 kHz' },
  'below-cd': { label: 'Below CD quality', cls: 'text-danger', hint: 'Under 16-bit or 44.1 kHz' },
  unreadable: { label: 'Unreadable', cls: 'text-muted', hint: 'ffmpeg could not read it as FLAC' },
}

// The FLACs in a folder you choose, checked for real CD quality. Read only: nothing is changed.
function QualitySection({ quality, running, run, message }) {
  const [folder, setFolder] = useState(quality.folder || '')
  const counts = quality.counts || {}
  const total = Object.values(counts).reduce((a, b) => a + b, 0)
  const problems = quality.problems || []
  const checked = quality.updated && !quality.updated.startsWith('0001')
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
      {message && <p className="text-[12px] text-muted mt-3">{message}</p>}
      {checked && (
        <>
          <div className="text-[12px] text-muted mt-3">Last checked {quality.folder} on {fmtDate(quality.updated)}</div>
          <div className="grid grid-cols-2 sm:grid-cols-5 gap-3 mt-3">
            <Tile label="FLACs checked" value={total} />
            {Object.entries(VERDICT).map(([k, v]) => <Tile key={k} label={v.label} value={counts[k] || 0} hint={v.hint} />)}
          </div>
          {problems.length === 0 ? <p className="text-[12px] text-muted mt-3">Every FLAC checked is real CD quality.</p> : (
            <div className="overflow-x-auto mt-3">
              <table className="w-full text-[12px] border-collapse">
                <thead>
                  <tr className="text-muted text-left">
                    <th className="font-normal py-1.5 pr-3">File</th>
                    <th className="font-normal py-1.5 pr-3">Verdict</th>
                    <th className="font-normal py-1.5 pr-3">Format</th>
                    <th className="font-normal py-1.5">Why</th>
                  </tr>
                </thead>
                <tbody>
                  {problems.map(q => {
                    const v = VERDICT[q.verdict] || { label: q.verdict, cls: 'text-muted' }
                    const slash = q.path.lastIndexOf('/')
                    return (
                      <tr key={q.path} className="border-t border-ui-border align-top">
                        <td className="py-1.5 pr-3 max-w-[320px]" title={q.path}>
                          <div className="text-white truncate">{q.path.slice(slash + 1)}</div>
                          <div className="text-muted truncate">{q.path.slice(0, slash)}</div>
                        </td>
                        <td className={`py-1.5 pr-3 whitespace-nowrap ${v.cls}`} title={v.hint}>{v.label}</td>
                        <td className="py-1.5 pr-3 text-muted whitespace-nowrap">
                          {q.sampleRate ? `${q.bitDepth}-bit/${q.sampleRate / 1000} kHz` : ''}
                        </td>
                        <td className="py-1.5 text-muted">{q.note}</td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </div>
  )
}

function Tile({ label, value, hint }) {
  return (
    <div className="border border-ui-border rounded-[6px] px-4 py-3" title={hint}>
      <div className="text-[24px] leading-none font-semibold text-white tabular-nums">{value}</div>
      <div className="text-[11px] text-muted uppercase tracking-[1px] mt-2">{label}</div>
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

export default function UpgradesSection() {
  const [data, setData] = useState(null)
  const [quality, setQuality] = useState(null)
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [running, setRunning] = useState(false)
  const [lastMode, setLastMode] = useState('')
  const [filter, setFilter] = useState('all')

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
    setLastMode(mode)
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
  const count = st => songs.filter(s => s.status === st).length
  const shown = filter === 'all' ? songs : songs.filter(s => s.status === filter)
  const updated = data.state.updated && !data.state.updated.startsWith('0001')

  return (
    <div className="mt-6 flex flex-col gap-8">
      <div>
        <div className="flex items-center justify-between gap-4 flex-wrap">
          <div>
            <SectionLabel className="">Explo downloads</SectionLabel>
            <div className="text-[12px] text-muted mt-1">
              {updated ? `Stats from ${fmtDate(data.state.updated)}` : 'No stats yet: refresh them to see your plays.'}
            </div>
          </div>
          <div className="flex gap-2">
            <Button disabled={running} onClick={() => run('stats')}>Refresh stats</Button>
            <Button disabled={running || count('eligible') === 0} onClick={() => run('run')}
              title="Upgrade the ready songs now (at most UPGRADE_MAX_PER_RUN)">Upgrade ready songs</Button>
          </div>
        </div>
        {message && lastMode !== 'quality' && <p className="text-[12px] text-muted mt-3">{message}</p>}
      </div>

      <div className="grid grid-cols-2 sm:grid-cols-5 gap-3">
        <Tile label="Downloads" value={songs.length} hint="Audio files in the download folder" />
        <Tile label="Played" value={songs.filter(s => s.plays > 0).length} hint="Played at least once in Navidrome" />
        <Tile label="Starred" value={songs.filter(s => s.starred).length} />
        <Tile label="Ready" value={count('eligible')} hint={STATUS.eligible.hint} />
        <Tile label="Upgraded" value={history.length} hint="Replaced by a lossless copy" />
      </div>

      <div>
        <SectionLabel>Most played</SectionLabel>
        <TopPlayed songs={songs} />
      </div>

      <div>
        <SectionLabel>Songs</SectionLabel>
        <div className="flex gap-1.5 flex-wrap mb-3">
          {FILTERS.map(f => {
            const n = f === 'all' ? songs.length : count(f)
            if (n === 0 && f !== 'all') return null
            return (
              <button key={f} onClick={() => setFilter(f)}
                className={`text-[11px] px-2.5 py-1 rounded-full border cursor-pointer bg-transparent ${filter === f ? 'border-accent text-white' : 'border-ui-border text-muted hover:text-white'}`}>
                {f === 'all' ? 'All' : STATUS[f].label} {n}
              </button>
            )
          })}
        </div>
        {shown.length === 0 ? <p className="text-[12px] text-muted">Nothing here.</p> : (
          <div className="overflow-x-auto">
            <table className="w-full text-[12px] border-collapse">
              <thead>
                <tr className="text-muted text-left">
                  <th className="font-normal py-1.5 pr-3">Song</th>
                  <th className="font-normal py-1.5 pr-3">Album</th>
                  <th className="font-normal py-1.5 pr-3">Format</th>
                  <th className="font-normal py-1.5 pr-3 text-right">Plays</th>
                  <th className="font-normal py-1.5 pr-3">Status</th>
                  <th className="font-normal py-1.5" />
                </tr>
              </thead>
              <tbody>
                {shown.map(s => {
                  const st = STATUS[s.status] || { label: s.status, cls: 'text-muted' }
                  return (
                    <tr key={s.path} className="border-t border-ui-border align-top">
                      <td className="py-1.5 pr-3 max-w-[260px]" title={s.path}>
                        <div className="text-white truncate">{s.starred && <span aria-label="starred">★ </span>}{s.title || s.path}</div>
                        <div className="text-muted truncate">{s.artist}</div>
                      </td>
                      <td className="py-1.5 pr-3 text-muted max-w-[180px] truncate">{s.album || '[Unknown Album]'}</td>
                      <td className="py-1.5 pr-3 text-muted whitespace-nowrap">{s.format}{s.bitRate ? ` ${s.bitRate}k` : ''}</td>
                      <td className="py-1.5 pr-3 text-white text-right tabular-nums">{s.plays}</td>
                      <td className={`py-1.5 pr-3 ${st.cls}`} title={s.note || st.hint}>{st.label}</td>
                      <td className="py-1.5 whitespace-nowrap text-right">
                        {CAN_UPGRADE.has(s.status) && (
                          <span className="flex gap-3 justify-end">
                            <button disabled={running} onClick={() => run('file', s.path)}
                              className="bg-transparent border-none text-muted hover:text-white cursor-pointer p-0 text-[11px] disabled:opacity-40">Upgrade now</button>
                            <button onClick={() => toggleNever(s.path, s.status !== 'never')}
                              className="bg-transparent border-none text-muted hover:text-white cursor-pointer p-0 text-[11px]">
                              {s.status === 'never' ? 'Allow' : 'Never'}
                            </button>
                          </span>
                        )}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <div>
        <SectionLabel>Upgraded</SectionLabel>
        {history.length === 0 ? <p className="text-[12px] text-muted">Nothing upgraded yet.</p> : (
          <div className="flex flex-col">
            {history.map(h => (
              <div key={h.from + h.at} className="border-t border-ui-border py-2 text-[12px]">
                <div className="text-white">{h.title} <span className="text-muted">· {h.artist} · {h.plays} plays · {fmtDate(h.at)}</span></div>
                <div className="text-muted break-all">{h.from} → {h.to}</div>
                {h.note && <div className="text-muted">{h.note}</div>}
              </div>
            ))}
          </div>
        )}
      </div>

      <QualitySection quality={quality} running={running} run={run} message={lastMode === 'quality' ? message : ''} />
    </div>
  )
}
