import { useNavigate, useSearchParams } from "@solidjs/router";
import { createSignal, Show } from "solid-js";
import { ApiError } from "../api/api";
import { login } from "../api/auth";
import { useAuth } from "../components/AuthProvider";
import { Field } from "../components/Field";

/** Only same-site paths: never redirect to another origin after login. */
export function safeNext(next: unknown): string {
  return typeof next === "string" && next.startsWith("/") && !next.startsWith("//") ? next : "/";
}

export default function Login() {
  const auth = useAuth();
  const navigate = useNavigate();
  const [search] = useSearchParams();
  const [error, setError] = createSignal<ApiError>();
  const [busy, setBusy] = createSignal(false);

  const submit = async (e: SubmitEvent & { currentTarget: HTMLFormElement }) => {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setBusy(true);
    setError(undefined);
    try {
      const user = await login({
        email: String(form.get("email")),
        password: String(form.get("password")),
      });
      auth.setUser(user);
      navigate(safeNext(search.next), { replace: true });
    } catch (err) {
      if (!(err instanceof ApiError)) throw err;
      setError(err);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div class="mx-auto max-w-sm">
      <h1 class="mb-6 text-2xl font-semibold">Log in</h1>
      <form onSubmit={submit} class="space-y-4" aria-busy={busy() ? "true" : undefined}>
        <Field
          label="Email"
          name="email"
          type="email"
          autocomplete="email"
          error={error()?.field("email")}
        />
        <Field
          label="Password"
          name="password"
          type="password"
          autocomplete="current-password"
          error={error()?.field("password")}
        />
        <Show when={error() && !Object.keys(error()!.errors).length}>
          <p class="text-sm text-red-600">{error()!.message}</p>
        </Show>
        <button
          type="submit"
          disabled={busy()}
          class="w-full rounded-md bg-zinc-900 px-3 py-2 font-medium text-white disabled:opacity-60"
        >
          Log in
        </button>
      </form>
      <p class="mt-4 text-sm text-zinc-600">
        No account?{" "}
        <a href="/register" class="underline">
          Register
        </a>
      </p>
    </div>
  );
}
