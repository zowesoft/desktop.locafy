import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";

import { Actor } from "../../bindings/locafy.dev/desktop/internal/activity/models";
import * as ProjectsService from "../../bindings/locafy.dev/desktop/internal/projects/service";
import type { Project } from "../../bindings/locafy.dev/desktop/internal/projects/models";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";

/*
 * Deleting a project always asks first and names what goes. The folder is
 * offered only for a managed project: a linked project's folder is the
 * owner's, so the engine keeps it whatever the operator asks.
 */
export function DeleteProjectDialog({
  project,
  open,
  onClose,
  onDeleted,
}: {
  project: Project;
  open: boolean;
  onClose: () => void;
  onDeleted: () => void;
}) {
  const managed = project.Kind === "managed";
  const [withFiles, setWithFiles] = useState(false);

  const remove = useMutation({
    mutationFn: () =>
      managed && withFiles
        ? ProjectsService.RemoveWithFiles(Actor.ActorUser, project.ID)
        : ProjectsService.Remove(project.ID),
    onSuccess: onDeleted,
  });

  // Each opening starts from the safe choice: the record only.
  useEffect(() => {
    if (!open) return;
    setWithFiles(false);
    remove.reset();
    // The mutation object is not a dependency: only a new opening resets.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, project.ID]);

  return (
    <AlertDialog open={open} onOpenChange={(next) => !next && !remove.isPending && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Delete {project.Name}?</AlertDialogTitle>
          <AlertDialogDescription>
            The project leaves Locafy, and the domains it holds are released. Nothing on disk is
            deleted unless you also choose the folder below.
          </AlertDialogDescription>
        </AlertDialogHeader>

        {managed ? (
          <label className="flex items-start gap-2 text-sm">
            <input
              type="checkbox"
              className="mt-1 size-4 shrink-0 accent-primary"
              aria-label="Also delete the folder"
              checked={withFiles}
              disabled={remove.isPending}
              onChange={(event) => setWithFiles(event.target.checked)}
            />
            <span className="min-w-0">
              <span className="block">Also delete the folder</span>
              <span className="block break-all font-mono text-xs text-muted-foreground">
                {project.RootPath}
              </span>
              <span className="block text-xs text-destructive">
                Its files are deleted. This cannot be undone, and Locafy refuses while an
                application or service of the project runs.
              </span>
            </span>
          </label>
        ) : (
          <p className="text-xs text-muted-foreground">
            This is a linked project, so its folder always stays: <span className="font-mono">{project.RootPath}</span>
          </p>
        )}

        {remove.error && (
          <p role="alert" className="text-sm text-destructive">
            Could not delete the project: {String(remove.error)}
          </p>
        )}

        <AlertDialogFooter>
          <AlertDialogCancel disabled={remove.isPending}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={remove.isPending}
            onClick={(event) => {
              event.preventDefault();
              remove.mutate();
            }}
          >
            {remove.isPending
              ? "Deleting…"
              : managed && withFiles
                ? "Delete project and folder"
                : "Delete"}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
