import { useState, type ReactNode } from "react";
import { useSession, useLogin, useEnableAuth } from "@/api/hooks";
import { Button } from "@/components/ui/Button";
import { Input } from "@/components/ui/Input";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/Card";
import { m } from "@/paraglide/messages";

/**
 * LoginGate asks for the operator account on a fresh install, then for a login,
 * and renders the SPA once the user holds a valid session cookie. Behind an
 * authenticating proxy (http.external_auth) neither is needed (ADR-0034).
 */
export function LoginGate({ children }: { children: ReactNode }) {
  const session = useSession();
  const login = useLogin();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");

  if (session.isLoading) {
    return <div className="p-10 text-sm text-muted-foreground">{m.comp_login_connecting()}</div>;
  }

  if (session.isError) {
    return (
      <div className="min-h-screen p-6 flex items-center justify-center">
        <Card className="w-full max-w-md">
          <CardHeader>
            <CardTitle>{m.comp_login_cannot_reach_api()}</CardTitle>
            <CardDescription>
              {m.comp_login_daemon_running({ error: String(session.error) })}
            </CardDescription>
          </CardHeader>
        </Card>
      </div>
    );
  }

  const status = session.data;
  if (status?.setup_required) {
    return <SetupForm />;
  }
  if (!status?.auth_enabled || status.authenticated) {
    return <>{children}</>;
  }

  return (
    <div className="min-h-screen p-4 sm:p-6 flex items-center justify-center bg-background">
      <Card className="w-full max-w-md">
        <CardHeader>
          <CardTitle>{m.comp_sign_in()}</CardTitle>
          <CardDescription>
            {m.comp_login_auth_enabled_notice()}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            className="flex flex-col gap-3"
            onSubmit={(e) => {
              e.preventDefault();
              login.mutate({ username, password });
            }}
          >
            <Input
              autoComplete="username"
              placeholder={m.comp_username()}
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              autoFocus
              required
              disabled={login.isPending}
            />
            <Input
              type="password"
              autoComplete="current-password"
              placeholder={m.comp_password()}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              required
              disabled={login.isPending}
            />
            {login.isError && (
              <div role="alert" className="text-sm text-destructive">{String(login.error)}</div>
            )}
            <Button
              type="submit"
              disabled={!username.trim() || !password || login.isPending}
            >
              {login.isPending ? m.comp_signing_in() : m.comp_sign_in()}
            </Button>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}

const MIN_PASSWORD = 12;

/** First start: nothing is reachable until the operator account exists. */
function SetupForm() {
  const create = useEnableAuth();
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const mismatch = confirmation !== "" && confirmation !== password;
  const ready = username.trim() !== "" && [...password].length >= MIN_PASSWORD && confirmation === password;

  return (
    <div className="min-h-screen p-4 sm:p-6 flex items-center justify-center bg-background">
      <Card className="w-full max-w-md">
        <CardHeader>
          <CardTitle>{m.comp_setup_title()}</CardTitle>
          <CardDescription>{m.comp_setup_intro()}</CardDescription>
        </CardHeader>
        <CardContent>
          <form
            className="flex flex-col gap-3"
            onSubmit={(e) => {
              e.preventDefault();
              if (ready) create.mutate({ username: username.trim(), password });
            }}
          >
            <Input
              autoComplete="username"
              aria-label={m.comp_username()}
              placeholder={m.comp_username()}
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              required
              disabled={create.isPending}
            />
            <Input
              type="password"
              autoComplete="new-password"
              aria-label={m.comp_password()}
              placeholder={m.comp_setup_password({ min: MIN_PASSWORD })}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoFocus
              required
              disabled={create.isPending}
            />
            <Input
              type="password"
              autoComplete="new-password"
              aria-label={m.comp_setup_confirm()}
              placeholder={m.comp_setup_confirm()}
              value={confirmation}
              onChange={(e) => setConfirmation(e.target.value)}
              aria-invalid={mismatch}
              required
              disabled={create.isPending}
            />
            {mismatch && <div role="alert" className="text-sm text-destructive">{m.comp_setup_mismatch()}</div>}
            {create.isError && (
              <div role="alert" className="text-sm text-destructive">{String(create.error)}</div>
            )}
            <Button type="submit" disabled={!ready || create.isPending}>
              {m.comp_setup_create()}
            </Button>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
