using System.Text.Json;
using Webong.Ext.System.Windows;

namespace Cymonkey.Windows.Media;

// Private stdio boundary: the Go viewer has already authorized the action
// and selected the target. There is no discovery, approval, or display input here.
internal static class WindowSurfaceCommand
{
    private static readonly JsonSerializerOptions Json = new(JsonSerializerDefaults.Web);

    private sealed record Target(ulong Handle, int Pid, string ProcessStartId, SurfaceBounds Bounds);
    private sealed record Operation(string Name, int X, int Y, int EndX, int EndY, int DeltaY,
        string? Button, string? Text, string? Key, int TextLimit);
    private sealed record Request(Target Target, Operation Operation, int MaxPixels, int MaxBytes, int TimeoutMs);

    internal static int Run()
    {
        try
        {
            using var input = Console.OpenStandardInput();
            var buffer = new byte[128 * 1024];
            var length = input.ReadAtLeast(buffer, buffer.Length, false);
            if (length == buffer.Length) return Fail("invalid");
            var request = JsonSerializer.Deserialize<Request>(buffer.AsSpan(0, length), Json);
            if (request?.Target is not { } target || request.Operation is not { } operation
                || target.Handle == 0 || target.Handle > nuint.MaxValue
                || request.TimeoutMs is < 1 or > 5000)
                return Fail("invalid");
            var desktop = new WindowSurface();
            var selected = desktop.ObserveWindow(unchecked((nint)target.Handle));
            if (selected.ProcessId != target.Pid || selected.ProcessStartId != target.ProcessStartId
                || selected.Bounds != target.Bounds)
                return Fail("stale");

            var timeout = TimeSpan.FromMilliseconds(request.TimeoutMs);
            using var deadline = new CancellationTokenSource(timeout);
            var token = deadline.Token;
            var point = new SurfacePoint(operation.X, operation.Y);
            switch (operation.Name)
            {
                case "display.capture":
                    if (request.MaxPixels is < 1 or > 16_777_216 || request.MaxBytes is < 1 or > (2 << 20))
                        return Fail("invalid");
                    var frame = desktop.CaptureAsync(selected, new(request.MaxPixels, request.MaxBytes, timeout), token)
                        .GetAwaiter().GetResult();
                    Console.Write(JsonSerializer.Serialize(new { ok = true, capture = new {
                        format = frame.Format, width = frame.Width, height = frame.Height, base64Data = frame.Data
                    } }, Json));
                    return 0;
                case "pointer.move": desktop.Move(selected, point, token); break;
                case "pointer.click":
                    var button = operation.Button switch
                    {
                        null or "left" => PointerButton.Left,
                        "right" => PointerButton.Right,
                        "middle" => PointerButton.Middle,
                        _ => throw new ArgumentException("Unsupported pointer button")
                    };
                    desktop.Click(selected, point, button, token);
                    break;
                case "pointer.drag":
                    desktop.Drag(selected, point, new(operation.EndX, operation.EndY), token);
                    break;
                case "pointer.scroll":
                    desktop.Scroll(selected, point, 0, operation.DeltaY, token);
                    break;
                case "keyboard.type":
                    if (string.IsNullOrEmpty(operation.Text) || operation.TextLimit is < 1 or > 10000)
                        return Fail("invalid");
                    desktop.TypeText(selected, operation.Text, new(operation.TextLimit, timeout), token);
                    break;
                case "keyboard.press":
                    desktop.PressKey(selected, operation.Key ?? "", cancellationToken: token);
                    break;
                default: return Fail("invalid");
            }
            Console.Write("{\"ok\":true}");
            return 0;
        }
        catch (SurfaceException error)
        {
            return Fail(error.Code switch
            {
                SurfaceError.Permission => "denied",
                SurfaceError.Stale => "stale",
                SurfaceError.NotFocused => "not_focused",
                SurfaceError.LimitExceeded => "limit",
                SurfaceError.InputBusy => "busy",
                _ => "unavailable"
            });
        }
        catch (Exception error) when (error is ArgumentException or JsonException or OverflowException)
        {
            return Fail("invalid");
        }
        catch (Exception error) when (error is PlatformNotSupportedException or OperationCanceledException or IOException)
        {
            return Fail("unavailable");
        }
    }

    private static int Fail(string code)
    {
        Console.Write(JsonSerializer.Serialize(new { ok = false, error = code }, Json));
        return 0;
    }
}
