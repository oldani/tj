import { createContext, createSignal, onSettled, useContext, type ParentComponent } from "solid-js";
import { logout as apiLogout, me, type User } from "../api/auth";

type Auth = {
  user: () => User | null | undefined;
  setUser: (user: User | null) => void;
  logout: () => Promise<void>;
};

const AuthContext = createContext<Auth>();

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
