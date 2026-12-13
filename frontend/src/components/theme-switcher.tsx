import { Monitor, Moon, Sun } from "lucide-react";

import { Theme } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useTheme } from "./theme-provider";

const options = [
  { value: Theme.ThemeLight, label: "Light", icon: Sun },
  { value: Theme.ThemeDark, label: "Dark", icon: Moon },
  { value: Theme.ThemeSystem, label: "System", icon: Monitor },
];

export function ThemeSwitcher({ collapsed = false }: { collapsed?: boolean }) {
  const { theme, setTheme } = useTheme();
  const current = options.find((option) => option.value === theme) ?? options[2];
  const CurrentIcon = current.icon;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="sm"
          aria-label={`Theme: ${current.label}`}
          className={cn(
            "w-full justify-start gap-2 px-3 text-muted-foreground hover:text-foreground",
            collapsed && "justify-center px-0",
          )}
        >
          <CurrentIcon className="size-4" aria-hidden="true" />
          {!collapsed && <span className="truncate">{current.label}</span>}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent side="right" align="end" className="w-40">
        <DropdownMenuRadioGroup
          value={theme}
          onValueChange={(value) => setTheme(value as Theme)}
        >
          {options.map((option) => (
            <DropdownMenuRadioItem key={option.value} value={option.value}>
              <option.icon className="size-4" aria-hidden="true" />
              <span>{option.label}</span>
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
