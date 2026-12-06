using Webong.Ext.System.Windows;

namespace Cymonkey.Windows.Surface;

/// <summary>
/// A host-approved Cymonkey viewer target backed by ext's revalidated window
/// reference. The host, not a remote request, supplies the selected HWND and
/// authorization callback. Reattach after a stale reference or resize.
/// </summary>
public sealed class SelectedWindowSurface
{
    private readonly WindowSurface native = new();
    private readonly WindowReference target;
    private readonly Func<string, bool> authorize;

    public SelectedWindowSurface(nint selectedWindow, Func<string, bool> authorize)
    {
        this.authorize = authorize ?? throw new ArgumentNullException(nameof(authorize));
        target = native.ObserveWindow(selectedWindow);
    }

    public string Id => target.Id;
    public SurfaceBounds Bounds => target.Bounds;

    public Task<SurfaceCapture> CaptureAsync(CaptureOptions? options = null,
        CancellationToken cancellationToken = default)
    {
        Require("display.capture");
        return native.CaptureAsync(target, options, cancellationToken);
    }

    public void Move(SurfacePoint point, CancellationToken cancellationToken = default)
    {
        Require("pointer.move");
        native.Move(target, point, cancellationToken);
    }

    public void Click(SurfacePoint point, PointerButton button = PointerButton.Left,
        CancellationToken cancellationToken = default)
    {
        Require("pointer.click");
        native.Click(target, point, button, cancellationToken);
    }

    public void Drag(SurfacePoint start, SurfacePoint end, CancellationToken cancellationToken = default)
    {
        Require("pointer.drag");
        native.Drag(target, start, end, cancellationToken);
    }

    public void Scroll(SurfacePoint point, int deltaX, int deltaY,
        CancellationToken cancellationToken = default)
    {
        Require("pointer.scroll");
        native.Scroll(target, point, deltaX, deltaY, cancellationToken);
    }

    public void TypeText(string text, InputOptions? options = null,
        CancellationToken cancellationToken = default)
    {
        Require("keyboard.type");
        native.TypeText(target, text, options, cancellationToken);
    }

    public void PressKey(string key, IReadOnlyList<string>? modifiers = null,
        CancellationToken cancellationToken = default)
    {
        Require("keyboard.press");
        native.PressKey(target, key, modifiers, cancellationToken);
    }

    private void Require(string capability)
    {
        if (!authorize(capability)) throw new UnauthorizedAccessException($"{capability} was not approved");
    }
}
