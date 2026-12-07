import { createContext, createSignal, onSettled, useContext, type ParentComponent } from "solid-js";
import { logout as apiLogout, me, type User } from "../api/auth";

type Auth = {
  /** The signed-in user; null when signed out, undefined while loading. */
  user: () => User | null | undefined;
  setUser: (user: User | null) => void;
  logout: () => Promise<void>;
};

const AuthContext = createContext<Auth>();

/** Loads the current user (/api/auth/me) once on boot. */
export const AuthProvider: ParentComponent = (props) => {
  const [user, setUser] = createSignal<User | null | undefined>(undefined);

  onSettled(() => {
    me().then(
      (u) => setUser(u),
      () => setUser(null),
    );
  });

  const auth: Auth = {
    user,
    setUser: (u) => setUser(u),
    logout: async () => {
      await apiLogout();
      setUser(null);
    },
  };

  return <AuthContext value={auth}>{props.children}</AuthContext>;
};

export const useAuth = () => useContext(AuthContext);
