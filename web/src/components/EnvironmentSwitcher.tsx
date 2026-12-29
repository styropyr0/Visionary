import { Boxes } from "lucide-react";
import { Select } from "./Select";
import { switchEnvironment, useEnvironments } from "../lib/environment";

/** Chooses which environment every page shows. Hidden until one has sent data. */
export function EnvironmentSwitcher() {
  const { data } = useEnvironments();
  if (!data || data.environments.length === 0) return null;
  const options = [{ value: "", label: "All environments" }, ...data.environments.map((e) => ({ value: e, label: e }))];
  return (
    <div className="workspace-switch">
      <Select value={data.selected} options={options} onChange={switchEnvironment} label="Environment" icon={<Boxes size={14} />} align="left" />
    </div>
  );
}
