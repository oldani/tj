import { Protected } from "../components/Protected";
import { useAuth } from "../components/AuthProvider";

export default function Home() {
  const auth = useAuth();
  return (
    <Protected>
      <h1 class="text-2xl font-semibold">Hello, {auth.user()?.name || auth.user()?.email}</h1>
      <p class="mt-2 text-zinc-600">
        Edit <code class="rounded bg-zinc-100 px-1">web/src/routes/index.tsx</code> to get started.
      </p>
    </Protected>
  );
}
