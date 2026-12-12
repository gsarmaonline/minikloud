import { Group, Text, useComputedColorScheme } from '@mantine/core'
import { useId } from 'react'

const PALETTE = {
  light: ['#4c6ef5', '#7048e8'],
  dark: ['#91a7ff', '#b197fc'],
}

/** The minikloud cloud, with a k cut out of it. It is drawn in the colours of the current scheme. */
export function LogoMark({ size = 28 }: { size?: number }) {
  const scheme = useComputedColorScheme('light')
  const [a, b] = PALETTE[scheme]
  const id = useId().replace(/:/g, '')
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" fill="none" role="img" aria-label="minikloud">
      <defs>
        <linearGradient id={`${id}g`} x1="4" y1="6" x2="28" y2="26" gradientUnits="userSpaceOnUse">
          <stop stopColor={a} />
          <stop offset="1" stopColor={b} />
        </linearGradient>
        <mask id={`${id}k`} maskUnits="userSpaceOnUse" x="0" y="0" width="32" height="32">
          <rect width="32" height="32" fill="#fff" />
          <g stroke="#000" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M12.6 11.2v11.2" />
            <path d="M12.6 17.4l5.6-5.8" />
            <path d="M14.9 16.2l3.5 6.2" />
          </g>
        </mask>
      </defs>
      <g fill={`url(#${id}g)`} mask={`url(#${id}k)`}>
        <rect x="3.5" y="17" width="25" height="8.5" rx="4.25" />
        <circle cx="10.5" cy="17.5" r="5.5" />
        <circle cx="17.5" cy="13" r="7.5" />
        <circle cx="24" cy="18.5" r="4.75" />
      </g>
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
