using System.IO.Compression;

var arguments = args.ToArray();
var source = Path.GetFullPath(Argument(arguments, "--source"));
var destination = Path.GetFullPath(Argument(arguments, "--destination"));
var probeOnly = arguments.Contains("--probe-only");
var temporary = destination + ".tmp";
var mcpArg = arguments.ToList().IndexOf("--mcp");
FileInfo? externalMcp = null;
if (mcpArg >= 0)
{
    if (mcpArg + 1 >= arguments.Length)
    {
        throw new ArgumentException("Missing --mcp");
    }
    externalMcp = new FileInfo(Path.GetFullPath(arguments[mcpArg + 1]));
    if (externalMcp.Directory?.FullName is string mcpDirectory &&
        string.Equals(
            mcpDirectory,
            source,
            StringComparison.OrdinalIgnoreCase))
    {
        throw new InvalidOperationException(
            "MCP source must be outside the runtime staging directory.");
    }
    if (!externalMcp.Exists)
    {
        throw new FileNotFoundException("MCP binary is missing.", externalMcp.FullName);
    }
}

var entries = Directory.EnumerateFileSystemEntries(
    source, "*", SearchOption.AllDirectories)
    .Where(path => !string.Equals(
        Path.GetRelativePath(source, path),
        Path.GetRelativePath(source, destination),
        StringComparison.OrdinalIgnoreCase))
    // The MCP is packaged exactly once from an explicit external file below.
    // An old archive copy in the staging tree would create a duplicate ZIP
    // entry and make standard ExtractToDirectory fail the entire install.
    .Where(path => !string.Equals(
        Path.GetRelativePath(source, path),
        "deployfix-mcp.exe",
        StringComparison.OrdinalIgnoreCase))
    .Where(path => !string.Equals(
        Path.GetRelativePath(source, path),
        "deployfix-mcp.archive.exe",
        StringComparison.OrdinalIgnoreCase))
    .ToArray();
if (entries.Length < 1000 && !probeOnly)
{
    throw new InvalidOperationException("Runtime staging is unexpectedly empty.");
}

if (File.Exists(temporary))
{
    File.Delete(temporary);
}
try
{
    using (var stream = new FileStream(
        temporary, FileMode.CreateNew, FileAccess.Write, FileShare.None,
        1024 * 1024, FileOptions.SequentialScan))
    using (var archive = new ZipArchive(stream, ZipArchiveMode.Create, false))
    {
        foreach (var path in entries)
        {
            var name = path.Substring(source.Length).TrimStart(
                Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar)
                .Replace('\\', '/');
            if ((File.GetAttributes(path) & FileAttributes.Directory) != 0)
            {
                archive.CreateEntry(name + "/");
                continue;
            }
            var entry = archive.CreateEntry(name, CompressionLevel.Optimal);
            using var input = new FileStream(
                path, FileMode.Open, FileAccess.Read, FileShare.Read,
                1024 * 1024, FileOptions.SequentialScan);
            using var output = entry.Open();
            input.CopyTo(output, 1024 * 1024);
        }
    }

    if (externalMcp is not null)
    {
        using var mcpArchive = ZipFile.Open(temporary, ZipArchiveMode.Update);
        var mcpEntry = mcpArchive.CreateEntry(
            "deployfix-mcp.exe", CompressionLevel.Optimal);
        using var mcpInput = externalMcp.OpenRead();
        using var mcpOutput = mcpEntry.Open();
        mcpInput.CopyTo(mcpOutput, 1024 * 1024);
    }

    using (var check = ZipFile.OpenRead(temporary))
    {
        var duplicated = check.Entries
            .GroupBy(entry => entry.FullName, StringComparer.Ordinal)
            .FirstOrDefault(group => group.Count() > 1);
        if (duplicated is not null)
        {
            throw new InvalidOperationException(
                "Runtime ZIP contains duplicate entry " + duplicated.Key);
        }
        var found = check.Entries
            .Select(entry => entry.FullName.TrimEnd('/'))
            .ToHashSet(StringComparer.Ordinal);
        if (!probeOnly)
        {
            foreach (var name in new[]
            {
                "python/python.exe",
                "python/Lib/os.py",
                "python/Lib/site-packages/openjiuwen/__init__.py",
                "ojw/__init__.py",
                "deployfix-mcp.exe",
                "BUILD-INFO.txt",
            })
            {
                if (!found.Contains(name))
                {
                    throw new InvalidOperationException(
                        "Runtime ZIP lacks " + name);
                }
            }
        }
        Console.WriteLine($"Archive entries: {found.Count:N0}");
    }

    File.Move(temporary, destination, true);
}
finally
{
    if (File.Exists(temporary))
    {
        File.Delete(temporary);
    }
}

static string Argument(IReadOnlyList<string> arguments, string name)
{
    var index = arguments.ToList().IndexOf(name);
    if (index < 0 || index + 1 >= arguments.Count)
    {
        throw new ArgumentException("Missing " + name);
    }
    return arguments[index + 1];
}
