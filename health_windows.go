//go:build windows

package main

import (
	"encoding/json"
	"strings"
)

const healthScript = `
$ErrorActionPreference='Continue'
$o=[ordered]@{}
try { $os=Get-CimInstance Win32_OperatingSystem; $o.OS="$($os.Caption)"; $o.Build="$($os.BuildNumber)"; $o.Version="$($os.Version)" } catch {}
try { $o.DisplayVersion=(Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion').DisplayVersion } catch {}
try { $cpu=@(Get-CimInstance Win32_Processor)[0]; $o.CPU="$($cpu.Name)".Trim(); $o.Cores=[int]$cpu.NumberOfCores; $o.Threads=[int]$cpu.NumberOfLogicalProcessors } catch {}
try { $mem=@(Get-CimInstance Win32_PhysicalMemory); $o.RamSticks=$mem.Count; $o.RamSpeed=[int](($mem | Measure-Object -Property ConfiguredClockSpeed -Maximum).Maximum) } catch {}
try {
  $o.Disks=@(Get-PhysicalDisk -ErrorAction Stop | ForEach-Object {
    $d=$_; $rel=$null
    try { $rel=$d | Get-StorageReliabilityCounter -ErrorAction Stop } catch {}
    [ordered]@{ Name="$($d.FriendlyName)"; Media="$($d.MediaType)"; Bus="$($d.BusType)"; Health="$($d.HealthStatus)";
      Size=[uint64]$d.Size; Wear=$(if($rel -and $null -ne $rel.Wear){[double]$rel.Wear}else{$null}); Temp=$(if($rel -and $rel.Temperature){[double]$rel.Temperature}else{$null}) } })
} catch { $o.Disks=@() }
try {
  $sysPart=Get-Partition -DriveLetter ($env:SystemDrive.TrimEnd(':')) -ErrorAction Stop
  $o.SystemDisk="$((Get-Disk -Number $sysPart.DiskNumber -ErrorAction Stop).FriendlyName)"
} catch { $o.SystemDisk="" }
try { $o.GPUs=@(Get-CimInstance Win32_VideoController | ForEach-Object { [ordered]@{ Name="$($_.Name)"; Driver="$($_.DriverVersion)";
  Date=$(if($_.DriverDate){$_.DriverDate.ToString('yyyy-MM-dd')}else{''}) } }) } catch { $o.GPUs=@() }
try { $o.Battery=[bool](Get-CimInstance Win32_Battery -ErrorAction Stop) } catch { $o.Battery=$false }
try { $o.Trim=((fsutil behavior query DisableDeleteNotify 2>$null) -join ' ') } catch { $o.Trim='' }
$o.RebootPending=(Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired') -or (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending')
try { $pf=@(Get-CimInstance Win32_PageFileUsage -ErrorAction Stop); $o.PageFileMB=[int](($pf | Measure-Object -Property AllocatedBaseSize -Sum).Sum) } catch { $o.PageFileMB=-1 }
ConvertTo-Json -InputObject $o -Compress -Depth 4`

func registerHealth() {
	register("health", func(json.RawMessage) (any, error) {
		var h HealthRaw
		out, err := ps(healthScript)
		if err != nil {
			h.Error = err.Error()
		} else if err := json.Unmarshal(out, &h); err != nil {
			h.Error = "could not read system info: " + err.Error()
		}
		m := memStatus()
		h.RamTotal, h.RamAvail = m.TotalPhys, m.AvailPhys
		h.CommitTotal, h.CommitUsed = m.TotalPageFile, m.TotalPageFile-m.AvailPageFile
		h.UptimeHours = uptime().Hours()
		h.SysDrive = systemDrive()
		h.DriveFree, h.DriveTotal, _ = diskFree(h.SysDrive)
		if s, err := activeScheme(); err == nil {
			h.PowerPlan, h.PowerGUID = s.Name, s.GUID
		}
		h.Admin = isAdmin()
		h.TrimKnown = strings.Contains(h.Trim, "DisableDeleteNotify")
		return buildHealth(h), nil
	})
}
