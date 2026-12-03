import { Text, Tooltip } from '@mantine/core'
import { useLayoutEffect, useRef, useState } from 'react'

// HoverName ellipsizes a label and shows the full text on hover once it
// actually overflows. Short names stay quiet.
export function HoverName({
  text,
  size = 'sm',
  fw,
  c,
}: {
  text: string
  size?: 'xs' | 'sm'
  fw?: number
  c?: string
}) {
  const ref = useRef<HTMLParagraphElement>(null)
  const [truncated, setTruncated] = useState(false)

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const measure = () => setTruncated(el.scrollWidth > el.clientWidth + 1)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [text])

  return (
    <Tooltip label={text} disabled={!truncated} multiline maw={440} openDelay={300} withinPortal>
      <Text ref={ref} size={size} fw={fw} c={c} truncate>
        {text}
      </Text>
    </Tooltip>
  )
}
