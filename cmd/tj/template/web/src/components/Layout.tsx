import { useNavigate } from "@solidjs/router";
import { Show, type ParentComponent } from "solid-js";
import { useAuth } from "@/components/AuthProvider";

export const Layout: ParentComponent = (props) => {
  const auth = useAuth();
  const navigate = useNavigate();

  const logout = async () => {
    await auth.logout();
    navigate("/login", { replace: true });
  };

  return (
    <div class="mx-auto flex min-h-dvh max-w-3xl flex-col px-4">
      <header class="flex h-14 items-center justify-between border-b border-zinc-200">
        <a href="/" class="font-semibold">
          Home
        </a>
        <Show
          when={auth.user()}
          fallback={
            <nav class="flex gap-4 text-sm">
              <a href="/login" class="hover:underline">
                Log in
              </a>
              <a href="/register" class="hover:underline">
                Register
              </a>
            </nav>
          }
        >
          <button type="button" onClick={logout} class="text-sm hover:underline">
            Log out
          </button>
        </Show>
      </header>
      <main class="flex-1 py-8">{props.children}</main>
    </div>
  );
};
