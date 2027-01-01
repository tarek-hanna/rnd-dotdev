import { type ReactNode, type SyntheticEvent, useEffect, useRef } from "react";

export interface ModalDialogProps {
  open: boolean;
  onClose: () => void;
  labelledBy: string;
  disableClose?: boolean;
  maxWidthClassName?: string;
  backdropClassName?: string;
  children: ReactNode;
}

function ModalDialogContent({
  onClose,
  labelledBy,
  disableClose = false,
  maxWidthClassName = "max-w-md",
  backdropClassName = "backdrop:bg-black/65 backdrop:backdrop-blur-xs",
  children,
}: Omit<ModalDialogProps, "open">) {
  const dialogRef = useRef<HTMLDialogElement | null>(null);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }

    const previouslyFocused =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;

    if (typeof dialog.showModal === "function") {
      if (!dialog.open) {
        dialog.showModal();
      }
    } else {
      dialog.setAttribute("open", "");
    }

    return () => {
      if (typeof dialog.close === "function") {
        if (dialog.open) {
          dialog.close();
        }
      } else {
        dialog.removeAttribute("open");
      }

      if (
        previouslyFocused?.isConnected &&
        (document.activeElement === null || document.activeElement === document.body)
      ) {
        previouslyFocused.focus();
      }
    };
  }, []);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }

    const handleMouseDown = (event: MouseEvent) => {
      if (!disableClose && event.target === dialog) {
        onClose();
      }
    };

    dialog.addEventListener("mousedown", handleMouseDown);
    return () => {
      dialog.removeEventListener("mousedown", handleMouseDown);
    };
  }, [disableClose, onClose]);

  const handleCancel = (event: SyntheticEvent<HTMLDialogElement>) => {
    event.preventDefault();
    if (!disableClose) {
      onClose();
    }
  };

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={labelledBy}
      onCancel={handleCancel}
      className={`m-auto w-[calc(100%-2rem)] overflow-visible border-0 bg-transparent p-0 text-inherit ${maxWidthClassName} ${backdropClassName}`}
    >
      {children}
    </dialog>
  );
}

export function ModalDialog({ open, ...props }: ModalDialogProps) {
  if (!open) {
    return null;
  }
  return <ModalDialogContent {...props} />;
}
