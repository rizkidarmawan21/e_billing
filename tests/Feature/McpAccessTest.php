<?php

namespace Tests\Feature;

use Illuminate\Foundation\Testing\RefreshDatabase;
use App\Models\Customer;
use App\Models\Payment;
use Illuminate\Support\Facades\DB;
use Tests\TestCase;

class McpAccessTest extends TestCase
{
    use RefreshDatabase;

    protected function setUp(): void
    {
        parent::setUp();
        config(['database.connections.mcp_readonly' => [
            'driver' => 'sqlite',
            'database' => ':memory:',
            'prefix' => '',
            'foreign_key_constraints' => true,
        ]]);
        DB::purge('mcp_readonly');
        DB::connection('mcp_readonly')->setPdo(DB::connection()->getPdo());
        DB::connection('mcp_readonly')->setReadPdo(DB::connection()->getPdo());
        config(['database.connections.mcp_readonly.username' => 'readonly']);
        config(['database.connections.mcp_readonly.password' => 'readonly-test-secret']);
    }

    public function test_related_models_inherit_the_read_only_connection(): void
    {
        $customer = (new Customer)->setConnection('mcp_readonly');
        $payment = (new Payment)->setConnection('mcp_readonly');

        $this->assertSame('mcp_readonly', $customer->package()->getRelated()->getConnectionName());
        $this->assertSame('mcp_readonly', $customer->payments()->getRelated()->getConnectionName());
        $this->assertSame('mcp_readonly', $payment->customer()->getRelated()->getConnectionName());
        $this->assertSame('mcp_readonly', $payment->package()->getRelated()->getConnectionName());
    }

    public function test_endpoint_is_off_by_default(): void
    {
        config(['mcp.enabled' => false]);
        $this->postJson('/mcp/billing', ['jsonrpc' => '2.0', 'id' => 1, 'method' => 'initialize'])->assertNotFound();
    }

    public function test_request_without_valid_client_token_is_rejected(): void
    {
        config(['mcp.enabled' => true]);
        DB::table('mcp_clients')->insert([
            'name' => 'known-client',
            'token_hash' => hash('sha256', 'valid-token'),
            'active' => true,
            'expires_at' => now()->addDay(),
            'allowed_ips' => null,
            'created_at' => now(),
            'updated_at' => now(),
        ]);

        $this->postJson('/mcp/billing', ['jsonrpc' => '2.0', 'id' => 1, 'method' => 'initialize'])
            ->assertUnauthorized();
    }

    public function test_expired_client_token_is_rejected(): void
    {
        config(['mcp.enabled' => true]);
        $token = 'expired-token';
        DB::table('mcp_clients')->insert([
            'name' => 'expired-client', 'token_hash' => hash('sha256', $token), 'active' => true,
            'expires_at' => now(), 'allowed_ips' => null, 'created_at' => now(), 'updated_at' => now(),
        ]);

        $this->withToken($token)->postJson('/mcp/billing', ['jsonrpc' => '2.0', 'id' => 1, 'method' => 'initialize'])->assertUnauthorized();
    }

    public function test_client_ip_allowlist_rejects_unlisted_ip(): void
    {
        config(['mcp.enabled' => true]);
        $token = 'restricted-token';
        DB::table('mcp_clients')->insert([
            'name' => 'restricted-client', 'token_hash' => hash('sha256', $token), 'active' => true,
            'expires_at' => now()->addDay(), 'allowed_ips' => '192.0.2.0/24', 'created_at' => now(), 'updated_at' => now(),
        ]);

        $this->withServerVariables(['REMOTE_ADDR' => '198.51.100.8'])->withToken($token)
            ->postJson('/mcp/billing', ['jsonrpc' => '2.0', 'id' => 1, 'method' => 'initialize'])->assertUnauthorized();
    }

    public function test_client_with_matching_cidr_passes_ip_restriction(): void
    {
        config(['mcp.enabled' => true]);
        $token = 'matching-ip-token';
        DB::table('mcp_clients')->insert([
            'name' => 'matching-client', 'token_hash' => hash('sha256', $token), 'active' => true,
            'expires_at' => now()->addDay(), 'allowed_ips' => '192.0.2.0/24', 'created_at' => now(), 'updated_at' => now(),
        ]);

        $response = $this->withServerVariables(['REMOTE_ADDR' => '192.0.2.77'])->withToken($token)
            ->postJson('/mcp/billing', ['jsonrpc' => '2.0', 'id' => 1, 'method' => 'initialize']);
        $this->assertNotSame(401, $response->status());
    }

    public function test_deleted_client_token_is_rejected(): void
    {
        config(['mcp.enabled' => true]);
        $token = 'deleted-token';
        $id = DB::table('mcp_clients')->insertGetId([
            'name' => 'deleted-client', 'token_hash' => hash('sha256', $token), 'active' => true,
            'expires_at' => now()->addDay(), 'allowed_ips' => null, 'created_at' => now(), 'updated_at' => now(),
        ]);
        DB::table('mcp_clients')->where('id', $id)->delete();

        $this->withToken($token)->postJson('/mcp/billing', ['jsonrpc' => '2.0', 'id' => 1, 'method' => 'initialize'])->assertUnauthorized();
    }

    public function test_revoked_client_token_is_rejected(): void
    {
        config(['mcp.enabled' => true]);
        DB::table('mcp_clients')->insert([
            'name' => 'revoked-client',
            'token_hash' => hash('sha256', 'revoked-token'),
            'active' => false,
            'expires_at' => now()->addDay(),
            'allowed_ips' => null,
            'created_at' => now(),
            'updated_at' => now(),
        ]);

        $this->withToken('revoked-token')
            ->postJson('/mcp/billing', ['jsonrpc' => '2.0', 'id' => 1, 'method' => 'initialize'])
            ->assertUnauthorized();
    }
}
