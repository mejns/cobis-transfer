//go:build windows

package main

import (
	"os/exec"
	"strings"
	"syscall"
)

// Modernes Windows-Ordnerauswahlfenster (IFileOpenDialog mit FOS_PICKFOLDERS) über
// PowerShell – ohne Zusatzprogramme. Das Fenster gehört zum Browserfenster im Vordergrund,
// damit es nicht dahinter verschwindet.
const pickScript = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class CoBiSPicker {
  [DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
  [ComImport, Guid("DC1C5A9C-E88A-4dde-A5A1-60F82A20AEF7")] class FileOpenDialogCoClass {}
  [ComImport, Guid("43826D1E-E718-42EE-BC55-A1E261C37BFE"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  interface IShellItem {
    void BindToHandler(); void GetParent();
    void GetDisplayName(uint sigdn, [MarshalAs(UnmanagedType.LPWStr)] out string name);
    void GetAttributes(); void Compare();
  }
  [DllImport("shell32.dll", CharSet = CharSet.Unicode, PreserveSig = false)]
  static extern void SHCreateItemFromParsingName(string path, IntPtr pbc, [MarshalAs(UnmanagedType.LPStruct)] Guid riid, out IShellItem item);
  [ComImport, Guid("42f85136-db7e-439c-85f1-e4075d135fc8"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  interface IFileOpenDialog {
    [PreserveSig] int Show(IntPtr parent);
    void SetFileTypes(); void SetFileTypeIndex(); void GetFileTypeIndex(); void Advise(); void Unadvise();
    void SetOptions(uint fos); void GetOptions(out uint fos);
    void SetDefaultFolder(IShellItem si); void SetFolder(IShellItem si); void GetFolder(); void GetCurrentSelection();
    void SetFileName(); void GetFileName();
    void SetTitle([MarshalAs(UnmanagedType.LPWStr)] string title);
    void SetOkButtonLabel([MarshalAs(UnmanagedType.LPWStr)] string label); void SetFileNameLabel();
    void GetResult(out IShellItem item);
  }
  public static string Pick(string title, string start, string ok) {
    IFileOpenDialog d = (IFileOpenDialog)new FileOpenDialogCoClass();
    uint o; d.GetOptions(out o); d.SetOptions(o | 0x20 | 0x40 | 0x800);
    d.SetTitle(title); d.SetOkButtonLabel(ok);
    if (!String.IsNullOrEmpty(start)) {
      try { IShellItem si; SHCreateItemFromParsingName(start, IntPtr.Zero, typeof(IShellItem).GUID, out si); d.SetFolder(si); } catch {}
    }
    if (d.Show(GetForegroundWindow()) != 0) return "";
    IShellItem r; d.GetResult(out r); string p; r.GetDisplayName(0x80058000, out p); return p;
  }
}
"@
[CoBiSPicker]::Pick($env:COBIS_TITLE, $env:COBIS_START, $env:COBIS_OK)
`

func pickDir(title, start string) (string, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", pickScript)
	cmd.Env = append(cmd.Environ(), "COBIS_TITLE="+title, "COBIS_START="+start, "COBIS_OK="+tr("Ordner wählen", "Choose folder"))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
