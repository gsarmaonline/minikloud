import { Group, Text, useComputedColorScheme } from '@mantine/core'
import { useId } from 'react'

const PALETTE = {
  light: ['#5c7cfa', '#7048e8'],
  dark: ['#748ffc', '#9775fa'],
}

/** The minikloud mark: a cloud with a dot, on a rounded tile. The tile is a little lighter in the dark scheme. */
export function LogoMark({ size = 28 }: { size?: number }) {
  const scheme = useComputedColorScheme('light')
  const [a, b] = PALETTE[scheme]
  const id = useId().replace(/:/g, '')
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" fill="none" role="img" aria-label="minikloud">
      <defs>
        <linearGradient id={id} x1="2" y1="2" x2="30" y2="30" gradientUnits="userSpaceOnUse">
          <stop stopColor={a} />
          <stop offset="1" stopColor={b} />
        </linearGradient>
      </defs>
      <rect width="32" height="32" rx="8" fill={`url(#${id})`} />
      <path
        d="M10.5 22.5a4.5 4.5 0 0 1-.4-8.98A6.2 6.2 0 0 1 22.1 13.6 4.5 4.5 0 0 1 22 22.5Z"
        stroke="#fff"
        strokeWidth="2.2"
        strokeLinejoin="round"
      />
      <circle cx="16" cy="18" r="1.8" fill="#fff" />
    </svg>
  )
}

/** The mark and the name. */
export function Logo({ size = 28, fz = 20 }: { size?: number; fz?: number }) {
  return (
    <Group gap={8} wrap="nowrap">
      <LogoMark size={size} />
      <Text fz={fz} lh={1} style={{ letterSpacing: '-0.02em' }}>
        <Text span fw={500} inherit>
          mini
        </Text>
        <Text span fw={800} inherit>
          kloud
        </Text>
      </Text>
    </Group>
  )
}
