<?php

namespace App\Http\Controllers;

use Illuminate\Http\Request;
use Illuminate\Support\Facades\DB;
use Illuminate\Validation\Rule;
use Illuminate\Validation\ValidationException;

class OwnerMcpClientController extends Controller
{
    public function index()
    {
        return view('owner.mcp-clients', [
            'clients' => DB::table('mcp_clients')->select(['id', 'name', 'active', 'allowed_ips', 'expires_at', 'created_at', 'updated_at'])->orderBy('name')->get(),
        ]);
    }

    public function store(Request $request)
    {
        $input = $this->validateClient($request, true);
        $token = $this->newToken();
        DB::table('mcp_clients')->insert([
            'name' => $input['name'], 'token_hash' => hash('sha256', $token), 'active' => true,
            'allowed_ips' => $this->normalizeIps($input['allowed_ips'] ?? ''),
            'expires_at' => now()->addDays($input['expires_in_days']), 'created_at' => now(), 'updated_at' => now(),
        ]);

        return redirect()->route('owner.mcp-clients.index')->with('issued_token', $token);
    }

    public function update(Request $request, int $client)
    {
        abort_unless(DB::table('mcp_clients')->where('id', $client)->exists(), 404);
        $input = $this->validateClient($request);
        DB::table('mcp_clients')->where('id', $client)->update([
            'allowed_ips' => $this->normalizeIps($input['allowed_ips'] ?? ''), 'updated_at' => now(),
        ]);

        return redirect()->route('owner.mcp-clients.index')->with('success', 'Allowlist IP diperbarui.');
    }

    public function rotate(Request $request, int $client)
    {
        abort_unless(DB::table('mcp_clients')->where('id', $client)->exists(), 404);
        $input = $request->validate(['expires_in_days' => ['required', 'integer', 'min:1', 'max:90']]);
        $token = $this->newToken();
        DB::table('mcp_clients')->where('id', $client)->update([
            'token_hash' => hash('sha256', $token), 'active' => true,
            'expires_at' => now()->addDays($input['expires_in_days']), 'updated_at' => now(),
        ]);

        return redirect()->route('owner.mcp-clients.index')->with('issued_token', $token);
    }

    public function destroy(int $client)
    {
        $deleted = DB::table('mcp_clients')->where('id', $client)->delete();
        abort_unless($deleted, 404);

        return redirect()->route('owner.mcp-clients.index')->with('success', 'Token dan client dihapus permanen.');
    }

    private function validateClient(Request $request, bool $withName = false): array
    {
        $rules = ['allowed_ips' => ['nullable', 'string', 'max:4000']];
        if ($withName) {
            $rules['name'] = ['required', 'string', 'max:80', 'regex:/^[A-Za-z0-9._-]+$/', Rule::unique('mcp_clients', 'name')];
            $rules['expires_in_days'] = ['required', 'integer', 'min:1', 'max:90'];
        }
        $input = $request->validate($rules);
        $ips = preg_split('/[\\r\\n,]+/', $input['allowed_ips'] ?? '', -1, PREG_SPLIT_NO_EMPTY);
        foreach ($ips as $entry) {
            $entry = trim($entry);
            $parts = explode('/', $entry);
            $ip = $parts[0];
            $packed = filter_var($ip, FILTER_VALIDATE_IP) ? inet_pton($ip) : false;
            $maxPrefix = $packed === false ? -1 : strlen($packed) * 8;
            $validPrefix = count($parts) === 1 || (count($parts) === 2 && ctype_digit($parts[1]) && (int) $parts[1] <= $maxPrefix);
            if ($packed === false || !$validPrefix) {
                throw ValidationException::withMessages(['allowed_ips' => "Alamat IP/CIDR tidak valid: {$entry}"]);
            }
        }

        return $input;
    }

    private function normalizeIps(string $ips): ?string
    {
        $items = array_values(array_unique(array_filter(array_map('trim', preg_split('/[\\r\\n,]+/', $ips)))));
        return $items === [] ? null : implode(',', $items);
    }

    private function newToken(): string
    {
        return rtrim(strtr(base64_encode(random_bytes(32)), '+/', '-_'), '=');
    }
}
