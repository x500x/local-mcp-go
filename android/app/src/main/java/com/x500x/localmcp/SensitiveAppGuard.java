package com.x500x.localmcp;

import android.content.Context;
import android.content.SharedPreferences;
import java.util.Arrays;
import java.util.Collections;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;

/**
 * Protects banking, payment, crypto wallet, and password manager apps from remote
 * screenshot, UI inspection, and input automation when they are in the foreground.
 * Enabled by default; supports user additions and "!package.name" exemptions.
 */
public final class SensitiveAppGuard {
    private static final String PREFS_NAME = "localmcp_security";
    private static final String KEY_ENABLED = "sensitive_app_guard_enabled";
    private static final String KEY_RULES = "sensitive_app_guard_rules";

    private static final Set<String> DEFAULT_SENSITIVE_PACKAGES = Collections.unmodifiableSet(new HashSet<>(Arrays.asList(
        // Payments & Wallets (CN & Global)
        "com.eg.android.AlipayGphone",
        "com.unionpay",
        "com.paypal.android.p2pmobile",
        "com.squareup.cash",
        "com.venmo",
        "com.google.android.apps.walletnfcrel",
        "com.samsung.android.spay",
        "com.huawei.wallet",
        "com.mipay.wallet",
        // Major Banks
        "com.icbc",
        "com.chinamworld.main",
        "com.android.bankabc",
        "com.chinamworld.bocmbci",
        "cmb.pb",
        "com.bankcomm.Bankcomm",
        "com.chase.sig.android",
        "com.infonow.bofa",
        "com.wf.wellsfargomobile",
        "com.citi.citimobile",
        "com.revolut.revolut",
        "com.transferwise.android",
        // Crypto Wallets & Exchanges
        "com.coinbase.android",
        "com.binance.dev",
        "io.metamask",
        "app.phantom",
        // Password Managers & 2FA Authenticators
        "com.onepassword.android",
        "com.x8bit.bitwarden",
        "com.kunzisoft.keepass.free",
        "com.lastpass.lpandroid",
        "com.google.android.apps.authenticator2",
        "com.azure.authenticator"
    )));

    private SensitiveAppGuard() {}

    public static boolean isEnabled(Context context) {
        if (context == null) return true;
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        return prefs.getBoolean(KEY_ENABLED, true);
    }

    public static void setEnabled(Context context, boolean enabled) {
        if (context == null) return;
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putBoolean(KEY_ENABLED, enabled)
            .apply();
    }

    public static boolean isSensitivePackage(Context context, String packageName) {
        if (packageName == null || packageName.trim().isEmpty()) return false;
        if (!isEnabled(context)) return false;
        String pkg = packageName.trim();
        String pkgLower = pkg.toLowerCase(Locale.ROOT);

        Set<String> customAdd = new HashSet<>();
        Set<String> customExempt = new HashSet<>();
        if (context != null) {
            String raw = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE).getString(KEY_RULES, "");
            if (raw != null && !raw.trim().isEmpty()) {
                for (String token : raw.split("[,;\\s]+")) {
                    String t = token.trim();
                    if (t.isEmpty()) continue;
                    if (t.startsWith("!") && t.length() > 1) {
                        customExempt.add(t.substring(1).toLowerCase(Locale.ROOT));
                    } else {
                        customAdd.add(t.toLowerCase(Locale.ROOT));
                    }
                }
            }
        }
        if (customExempt.contains(pkgLower)) return false;
        if (customAdd.contains(pkgLower)) return true;
        for (String defPkg : DEFAULT_SENSITIVE_PACKAGES) {
            if (defPkg.equalsIgnoreCase(pkg)) return true;
        }
        return false;
    }

    /**
     * Returns an error message if the foreground app is protected, or null if allowed.
     */
    public static String checkForegroundBlocked(Context context, LocalMcpAccessibilityService svc) {
        if (svc == null || !isEnabled(context)) return null;
        String fg = svc.getForegroundPackage();
        if (isSensitivePackage(context, fg)) {
            return "blocked by Sensitive App Guard: foreground app " + fg + " is protected";
        }
        return null;
    }
}
