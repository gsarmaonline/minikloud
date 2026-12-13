import { Alert, Box, Group, Text } from '@mantine/core'
import { FitAddon } from '@xterm/addon-fit'
import { Terminal as Xterm } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import { useEffect, useRef, useState } from 'react'

/**
 * A shell on a node, over a WebSocket to minikloud, which holds the SSH
 * connection. Typing is sent as bytes; the size of the window is sent when it
 * changes.
 */
export default function Terminal({ nodeId }: { nodeId: number }) {
  const box = useRef<HTMLDivElement>(null)
  const [state, setState] = useState<'connecting' | 'open' | 'closed'>('connecting')
  const [why, setWhy] = useState('')

  useEffect(() => {
    const el = box.current
    if (!el) return
    const term = new Xterm({
      cursorBlink: true,
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      fontSize: 13,
      theme: { background: '#101113' },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(el)
    fit.fit()

    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    const ws = new WebSocket(`${proto}://${location.host}/api/nodes/${nodeId}/terminal?cols=${term.cols}&rows=${term.rows}`)
    ws.binaryType = 'arraybuffer'
    const enc = new TextEncoder()
    ws.onopen = () => {
      setState('open')
      term.focus()
    }
    // Text messages are the server's notes, such as how the shell ended; the terminal shows bytes.
    ws.onmessage = (e) => {
      if (typeof e.data !== 'string') term.write(new Uint8Array(e.data as ArrayBuffer))
    }
    ws.onclose = (e) => {
      setState('closed')
      setWhy(e.reason)
      term.write('\r\n\x1b[2m[connection closed]\x1b[0m\r\n')
    }
    const data = term.onData((d) => ws.readyState === WebSocket.OPEN && ws.send(enc.encode(d)))
    const resize = () => {
      fit.fit()
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
    }
    const ro = new ResizeObserver(resize)
    ro.observe(el)
    return () => {
      ro.disconnect()
      data.dispose()
      ws.close()
      term.dispose()
    }
  }, [nodeId])

  return (
    <div>
      <Group justify="space-between" mb="xs">
        <Text size="sm" c="dimmed">
          A shell as the node&apos;s SSH user. Closing this tab or leaving the page ends it, and so does half an hour without typing.
        </Text>
        <Text size="xs" c={state === 'open' ? 'teal' : 'dimmed'}>
          {state === 'connecting' ? 'Connecting…' : state === 'open' ? 'Connected' : 'Closed'}
        </Text>
      </Group>
      {state === 'closed' && why && (
        <Alert color="orange" mb="xs">
          {why}
        </Alert>
      )}
      <Box ref={box} h={460} p={8} style={{ background: '#101113', borderRadius: 8 }} />
    </div>
  )
}
