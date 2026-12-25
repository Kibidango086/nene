"use client"
import * as React from "react"
import {
  HaloSelect,
  HaloSelectTrigger,
  HaloSelectValue,
  HaloSelectContent,
  HaloSelectItem,
  HaloSelectTrailingIndicator,
} from "@/components/ui/halo-select"
import { cn } from "@/lib/utils"

export interface HaloSelectOption {
  value: string
  label: string
  sublabel?: string
}

export interface SelectControlProps {
  value: string
  onValueChange: (value: string) => void
  options: HaloSelectOption[]
  placeholder?: string
  className?: string
  triggerClassName?: string
  disabled?: boolean
  compact?: boolean
}

/** Cult UI HaloSelect composed into the compact Alma select control. */
export function SelectControl({ value, onValueChange, options, placeholder = "Select", className, triggerClassName, disabled, compact }: SelectControlProps) {
  return (
    <HaloSelect
      value={value}
      onValueChange={(v) => onValueChange(String(v ?? ""))}
      placeholder={placeholder}
      className={className}
      disabled={disabled}
      items={options.map((o) => ({ value: o.value, label: o.label }))}
    >
      <HaloSelectTrigger
        className={cn(
          compact ? "h-[26px] min-h-0 gap-1 rounded-[7px] border-transparent px-1.5 text-[11.5px]" : "h-[34px] min-h-0 rounded-[7px] px-2.5 text-[12.5px]",
          triggerClassName
        )}
      >
        <HaloSelectValue className={compact ? "text-[11.5px]" : "text-[12.5px]"} />
        <HaloSelectTrailingIndicator className="size-4" />
      </HaloSelectTrigger>
      <HaloSelectContent className="min-w-[180px]">
        {options.map((o, i) => (
          <HaloSelectItem key={o.value} value={o.value} index={i}>
            {o.sublabel ? `${o.label} · ${o.sublabel}` : o.label}
          </HaloSelectItem>
        ))}
      </HaloSelectContent>
    </HaloSelect>
  )
}
