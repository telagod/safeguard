import {
  Bot,
  Compass,
  Cpu,
  Database,
  FileText,
  Network,
  Radar,
  Shield,
  Terminal,
} from "lucide-react";
import { AGENT_COLOR_STYLE } from "../lib/format";

export function AgentAvatar({
  avatar,
  color,
  size = "md",
}: {
  avatar?: string;
  color?: string;
  size?: "sm" | "md" | "lg";
}) {
  const cls =
    AGENT_COLOR_STYLE[color || "cyan"] || AGENT_COLOR_STYLE.cyan;
  const dim =
    size === "sm"
      ? "w-7 h-7 rounded-lg"
      : size === "lg"
      ? "w-10 h-10 rounded-xl"
      : "w-8 h-8 rounded-lg";
  const iconCls = size === "sm" ? "w-3.5 h-3.5" : size === "lg" ? "w-5 h-5" : "w-4 h-4";

  const renderIcon = () => {
    switch (avatar) {
      case "compass":
        return <Compass className={iconCls} />;
      case "network":
        return <Network className={iconCls} />;
      case "terminal":
        return <Terminal className={iconCls} />;
      case "shield":
        return <Shield className={iconCls} />;
      case "file-text":
        return <FileText className={iconCls} />;
      case "radar":
        return <Radar className={iconCls} />;
      case "database":
        return <Database className={iconCls} />;
      case "cpu":
        return <Cpu className={iconCls} />;
      default:
        return <Bot className={iconCls} />;
    }
  };

  return (
    <span
      className={`inline-flex shrink-0 items-center justify-center border ${dim} ${cls}`}
    >
      {renderIcon()}
    </span>
  );
}
