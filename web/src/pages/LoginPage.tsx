import {
  Alert,
  Anchor,
  Button,
  Center,
  Group,
  Paper,
  PasswordInput,
  Stack,
  Text,
  TextInput,
  Title,
} from '@mantine/core'
import { useForm } from '@mantine/form'
import { IconAlertCircle, IconArrowLeft, IconCloud } from '@tabler/icons-react'
import { Navigate, useLocation, useNavigate } from 'react-router'

import { useCurrentUser, useLogin } from '../auth'

export function LoginPage() {
  const { data: user } = useCurrentUser()
  const login = useLogin()
  const navigate = useNavigate()
  const location = useLocation()
  const from = (location.state as { from?: string } | null)?.from ?? '/'

  const form = useForm({
    mode: 'uncontrolled',
    initialValues: { username: '', password: '' },
    validate: {
      username: (v) => (v.trim() ? null : 'Enter your username'),
      password: (v) => (v ? null : 'Enter your password'),
    },
  })

  if (user) return <Navigate to={from} replace />

  return (
    <Center mih="100dvh" p="md">
      <Paper withBorder shadow="md" p="xl" radius="md" w="100%" maw={400}>
        <form
          onSubmit={form.onSubmit((values) =>
            login.mutate(values, { onSuccess: () => navigate(from, { replace: true }) }),
          )}
        >
          <Stack>
            <Stack gap={4} align="center">
              <Group gap="xs">
                <IconCloud size={28} />
                <Title order={2}>minikloud</Title>
              </Group>
              <Text c="dimmed" size="sm">
                Sign in to your account
              </Text>
            </Stack>

            {login.isError && (
              <Alert color="red" icon={<IconAlertCircle size={18} />}>
                {login.error.message}
              </Alert>
            )}

            <TextInput
              label="Username"
              autoComplete="username"
              autoFocus
              key={form.key('username')}
              {...form.getInputProps('username')}
            />
            <PasswordInput
              label="Password"
              autoComplete="current-password"
              key={form.key('password')}
              {...form.getInputProps('password')}
            />
            <Button type="submit" fullWidth loading={login.isPending}>
              Sign in
            </Button>
          </Stack>
        </form>
        {/* A plain link: the website is served by minikloud, outside the SPA's routes. */}
        <Group justify="center" mt="md">
          <Anchor href="/about/" size="sm" c="dimmed">
            <Group gap={4} component="span">
              <IconArrowLeft size={14} />
              Back to the website
            </Group>
          </Anchor>
        </Group>
      </Paper>
    </Center>
  )
}
