<?php

namespace App\Http\Controllers;

use Illuminate\Http\Request;
use Illuminate\Support\Facades\DB;
use Illuminate\Validation\Rule;

class OwnerMcpClientController extends Controller
{
    public function index()
    {
        return view('owner.mcp-clients', [
            'clients' => DB::table('mcp_clients')->select(['id', 'name', 'active', 'created_at', 'updated_at'])->orderBy('name')->get(),
        ]);
    }

    public function store(Request $request)
    {
        $input = $request->validate(['name' => ['required', 'string', 'max:80', 'regex:/^[A-Za-z0-9._-]+$/', Rule::unique('mcp_clients', 'name')]]);
        $token = $this->newToken();
        DB::table('mcp_clients')->insert([
            'name' => $input['name'], 'token_hash' => hash('sha256', $token),
            'active' => true, 'created_at' => now(), 'updated_at' => now(),
        ]);

        return redirect()->route('owner.mcp-clients.index')->with('issued_token', $token);
    }

    public function rotate(int $client)
    {
        abort_unless(DB::table('mcp_clients')->where('id', $client)->exists(), 404);
        $token = $this->newToken();
        DB::table('mcp_clients')->where('id', $client)->update([
            'token_hash' => hash('sha256', $token), 'active' => true, 'updated_at' => now(),
        ]);

        return redirect()->route('owner.mcp-clients.index')->with('issued_token', $token);
    }

    public function revoke(int $client)
    {
        $updated = DB::table('mcp_clients')->where('id', $client)->where('active', true)->update([
            'active' => false, 'updated_at' => now(),
        ]);
        abort_unless($updated, 404);

        return redirect()->route('owner.mcp-clients.index')->with('success', 'Akses client dicabut.');
    }

    private function newToken(): string
    {
        return rtrim(strtr(base64_encode(random_bytes(32)), '+/', '-_'), '=');
    }
}
