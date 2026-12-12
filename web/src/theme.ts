import { Badge, createTheme } from '@mantine/core'

export const theme = createTheme({
  primaryColor: 'indigo',
  defaultRadius: 'md',
  // Mantine's default is the arrow, for buttons, nav links, tabs and switches.
  cursorType: 'pointer',
  components: {
    // Badges hold short status words; never clip them to an ellipsis
    // (tables otherwise shrink them to their min-content width).
    Badge: Badge.extend({
      styles: { root: { flexShrink: 0, minWidth: 'max-content' }, label: { overflow: 'visible' } },
    }),
  },
})
