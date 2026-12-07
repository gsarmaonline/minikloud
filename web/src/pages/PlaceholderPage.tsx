import { Card, Stack, Text, Title } from '@mantine/core'

export function PlaceholderPage({ title, description }: { title: string; description: string }) {
  return (
    <Stack>
      <Title order={2}>{title}</Title>
      <Card withBorder padding="xl">
        <Text c="dimmed">{description}</Text>
      </Card>
    </Stack>
  )
}
