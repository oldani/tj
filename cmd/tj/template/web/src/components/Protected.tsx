import { useLocation, useNavigate } from "@solidjs/router";
import { createEffect, Show, type ParentComponent } from "solid-js";
import { useAuth } from "./AuthProvider";

/** Renders its children for signed-in users and sends everyone else to /login. */
export const Protected: ParentComponent = (props) => {
  const auth = useAuth();
  const navigate = useNavigate();
  const location = useLocation();

  createEffect(
    () => ({ user: auth.user(), here: location.pathname + location.search }),
    ({ user, here }) => {
      if (user === null) {
        navigate(`/login?next=${encodeURIComponent(here)}`, { replace: true });
      }
    },
  );

  return (
    <Show when={auth.user()} fallback={<p class="text-sm text-zinc-500">Loading…</p>}>
      {props.children}
    </Show>
  );
};
