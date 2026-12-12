import { useEffect, useRef, useState } from 'react'

export type Line = { name: string; color: string; points: { t: number; v: number }[] }

const H = 170
const PAD = { l: 52, r: 12, t: 10, b: 22 }

function niceMax(v: number) {
  if (v <= 0) return 1
  const p = Math.pow(10, Math.floor(Math.log10(v)))
  for (const m of [1, 2, 2.5, 5, 10]) if (v <= m * p) return m * p
  return 10 * p
}

function useWidth() {
  const ref = useRef<HTMLDivElement>(null)
  const [w, setW] = useState(600)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const ro = new ResizeObserver(() => setW(Math.max(280, el.clientWidth)))
    ro.observe(el)
    setW(Math.max(280, el.clientWidth))
    return () => ro.disconnect()
  }, [])
  return [ref, w] as const
}

function tick(t: number, span: number) {
  const d = new Date(t * 1000)
  const hm = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  return span > 36 * 3600 ? `${d.toLocaleDateString([], { month: 'short', day: 'numeric' })} ${hm}` : hm
}

/**
 * A line chart over time. A gap longer than three steps, a node that was off
 * or unreachable, breaks the line instead of joining across it.
 */
export function Chart({
  lines, from, to, step, format, max,
}: {
  lines: Line[]
  from: number
  to: number
  step: number
  format: (v: number) => string
  /** Fixes the top of the axis, like 100 for a percentage. */
  max?: number
}) {
  const [ref, W] = useWidth()
  const [hover, setHover] = useState<number | null>(null)
  const top = max ?? niceMax(Math.max(0, ...lines.flatMap((l) => l.points.map((p) => p.v))) * 1.1)
  const iw = W - PAD.l - PAD.r
  const ih = H - PAD.t - PAD.b
  const x = (t: number) => PAD.l + ((t - from) / Math.max(1, to - from)) * iw
  const y = (v: number) => PAD.t + ih - (Math.min(v, top) / top) * ih
  const span = to - from

  const path = (pts: Line['points']) => {
    let d = ''
    let prev = -Infinity
    for (const p of pts) {
      d += `${p.t - prev > step * 3 ? 'M' : 'L'}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`
      prev = p.t
    }
    return d
  }
  const empty = lines.every((l) => l.points.length === 0)
  const ts = Array.from(new Set(lines.flatMap((l) => l.points.map((p) => p.t)))).sort((a, b) => a - b)
  const near = hover === null ? null : ts.reduce<number | null>((b, t) => (b === null || Math.abs(t - hover) < Math.abs(b - hover) ? t : b), null)

  return (
    <div ref={ref} style={{ position: 'relative' }}>
      <svg
        width={W}
        height={H}
        role="img"
        onMouseLeave={() => setHover(null)}
        onMouseMove={(e) => {
          const r = e.currentTarget.getBoundingClientRect()
          setHover(from + ((e.clientX - r.left - PAD.l) / iw) * span)
        }}
      >
        {[0, 0.5, 1].map((f) => (
          <g key={f}>
            <line x1={PAD.l} x2={W - PAD.r} y1={y(top * f)} y2={y(top * f)} stroke="var(--mantine-color-default-border)" strokeDasharray={f === 0 ? undefined : '3 3'} />
            <text x={PAD.l - 6} y={y(top * f) + 4} textAnchor="end" fontSize={11} fill="var(--mantine-color-dimmed)">{format(top * f)}</text>
          </g>
        ))}
        {[0, 0.25, 0.5, 0.75, 1].map((f) => (
          <text key={f} x={PAD.l + f * iw} y={H - 5} textAnchor={f === 0 ? 'start' : f === 1 ? 'end' : 'middle'} fontSize={11} fill="var(--mantine-color-dimmed)">
            {tick(from + f * span, span)}
          </text>
        ))}
        {lines.map((l) => (
          <g key={l.name}>
            {lines.length === 1 && l.points.length > 1 && (
              <path d={`${path(l.points)}L${x(l.points[l.points.length - 1].t)},${y(0)}L${x(l.points[0].t)},${y(0)}Z`} fill={l.color} opacity={0.12} stroke="none" />
            )}
            <path d={path(l.points)} fill="none" stroke={l.color} strokeWidth={1.6} strokeLinejoin="round" />
            {/* A line needs two points: show the points while there are few, so a new measure is visible. */}
            {l.points.length <= 90 &&
              l.points.map((p) => <circle key={p.t} cx={x(p.t)} cy={y(p.v)} r={l.points.length < 12 ? 3 : 2} fill={l.color} />)}
          </g>
        ))}
        {near !== null && <line x1={x(near)} x2={x(near)} y1={PAD.t} y2={PAD.t + ih} stroke="var(--mantine-color-dimmed)" strokeDasharray="2 2" />}
        {empty && (
          <text x={W / 2} y={H / 2} textAnchor="middle" fontSize={13} fill="var(--mantine-color-dimmed)">
            Nothing measured in this time yet
          </text>
        )}
      </svg>
      {near !== null && (
        <div
          style={{
            position: 'absolute', top: 4, left: Math.min(Math.max(x(near) + 8, 0), W - 170), pointerEvents: 'none',
            background: 'var(--mantine-color-body)', border: '1px solid var(--mantine-color-default-border)',
            borderRadius: 6, padding: '4px 8px', fontSize: 12, boxShadow: 'var(--mantine-shadow-sm)',
          }}
        >
          <div style={{ color: 'var(--mantine-color-dimmed)' }}>{new Date(near * 1000).toLocaleString()}</div>
          {lines.map((l) => {
            const p = l.points.find((q) => q.t === near)
            return p ? (
              <div key={l.name}>
                <span style={{ color: l.color }}>●</span> {l.name}: <b>{format(p.v)}</b>
              </div>
            ) : null
          })}
        </div>
      )}
    </div>
  )
}
