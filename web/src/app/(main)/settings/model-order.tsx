"use client";

import type { ReactNode } from "react";

import { closestCenter, DndContext, KeyboardSensor, PointerSensor, useSensor, useSensors } from "@dnd-kit/core";
import {
  arrayMove,
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { ChevronDown, ChevronUp, GripVertical } from "lucide-react";

import { moduleInsetClass } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import type { LLMProfile } from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import { useText } from "./common";

type OrderProps = {
  items: LLMProfile[];
  disabled: boolean;
  onReorder: (before: number[], order: number[]) => void;
  children: (model: LLMProfile, primary: boolean) => ReactNode;
  usable: number[];
  rowClassName?: (model: LLMProfile) => string | undefined;
};

export function ModelOrder({ items, disabled, onReorder, children, usable, rowClassName }: OrderProps) {
  const t = useText();
  const sensors = useSensors(
    useSensor(PointerSensor),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const chain = items.filter((p) => p.is_default || !p.pool_exclude);
  const manual = items.filter((p) => !p.is_default && p.pool_exclude);
  const ids = chain.map((p) => p.id);
  const primary = chain.find((p) => usable.includes(p.id));
  function move(from: number, to: number) {
    if (disabled || from === to || !chain[from] || !chain[to]) return;
    onReorder(ids, arrayMove(ids, from, to));
  }
  if (!items.length) return null;
  return (
    <>
      <DndContext
        sensors={sensors}
        collisionDetection={closestCenter}
        onDragEnd={({ active, over }) => {
          if (over) move(ids.indexOf(Number(active.id)), ids.indexOf(Number(over.id)));
        }}
      >
        <SortableContext items={ids} strategy={verticalListSortingStrategy}>
          <ol aria-label={t("回退排序", "Fallback order")} className="space-y-2">
            {chain.map((p, i) => (
              <ModelRow
                key={p.id}
                model={p}
                index={i}
                count={ids.length}
                disabled={disabled}
                move={move}
                className={rowClassName?.(p)}
              >
                {children(p, p === primary)}
              </ModelRow>
            ))}
          </ol>
        </SortableContext>
      </DndContext>
      {!primary && (
        <p className="text-sm text-muted-foreground" role="status">
          {t("暂无可自动调用的模型。", "No models available for automatic selection.")}
        </p>
      )}
      {manual.length > 0 && (
        <>
          <h3 className="pt-2 text-sm font-medium">{t("仅手动使用", "Manual only")}</h3>
          {manual.map((p) => (
            <fieldset
              key={p.id}
              aria-label={p.name}
              className={cn(
                moduleInsetClass,
                "flex min-w-0 flex-wrap items-center gap-3 p-3 text-xs shadow-xs",
                rowClassName?.(p),
              )}
            >
              {children(p, false)}
            </fieldset>
          ))}
        </>
      )}
    </>
  );
}

function ModelRow({
  model,
  index,
  count,
  disabled,
  move,
  className,
  children,
}: {
  model: LLMProfile;
  index: number;
  count: number;
  disabled: boolean;
  move: (from: number, to: number) => void;
  className?: string;
  children: ReactNode;
}) {
  const t = useText();
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({
    id: model.id,
    disabled: disabled || count < 2,
  });
  const label = t("拖动排序", "Drag to reorder") + " " + model.name;
  return (
    <li
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn(
        "relative min-w-0",
        moduleInsetClass,
        "shadow-xs",
        model.disabled && "bg-muted/40 dark:bg-muted/40",
        className,
        isDragging && "z-10 bg-card shadow-lg ring-1 ring-primary dark:bg-card",
      )}
    >
      <fieldset aria-label={model.name} className="flex min-w-0 items-center gap-2 p-3 pl-2 text-xs">
        <button
          type="button"
          ref={setActivatorNodeRef}
          {...attributes}
          {...listeners}
          disabled={disabled || count < 2}
          aria-label={label}
          title={label}
          className="flex h-11 touch-none select-none items-center gap-1 rounded-md px-1 text-muted-foreground tabular-nums enabled:cursor-grab enabled:hover:bg-muted enabled:active:cursor-grabbing"
        >
          <GripVertical className="size-4" />
          <span className="min-w-4 text-sm font-medium">{index + 1}</span>
        </button>
        {count > 1 && (
          <div className="flex flex-col pr-1">
            {[-1, 1].map((delta) => (
              <Button
                key={delta}
                type="button"
                size="icon"
                variant="ghost"
                className="size-6"
                aria-label={model.name + (delta < 0 ? t("上移", " up") : t("下移", " down"))}
                disabled={disabled || index + delta < 0 || index + delta >= count}
                onClick={() => move(index, index + delta)}
              >
                {delta < 0 ? <ChevronUp /> : <ChevronDown />}
              </Button>
            ))}
          </div>
        )}
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-3">{children}</div>
      </fieldset>
    </li>
  );
}
