<?php

namespace Tests\Feature;

use App\Models\User;
use Illuminate\Foundation\Testing\RefreshDatabase;
use Illuminate\Support\Facades\DB;
use Tests\TestCase;

class OwnerMcpClientManagementTest extends TestCase
{
    use RefreshDatabase;

    public function test_owner_can_create_rotate_and_revoke_a_client(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']))
            ->post(route('owner.mcp-clients.store'), ['name' => 'reporting-agent', 'expires_in_days' => 90, 'allowed_ips' => "192.0.2.4\n2001:db8::/32"])
            ->assertRedirect(route('owner.mcp-clients.index'));
        $firstToken = session('issued_token');
        $client = DB::table('mcp_clients')->where('name', 'reporting-agent')->first();

        $this->assertNotEmpty($firstToken);
        $this->assertSame(hash('sha256', $firstToken), $client->token_hash);
        $this->assertTrue((bool) $client->active);
        $this->assertSame('192.0.2.4,2001:db8::/32', $client->allowed_ips);
        $this->assertEqualsWithDelta(90, now()->diffInDays($client->expires_at), 1);

        $this->post(route('owner.mcp-clients.rotate', $client->id), ['expires_in_days' => 30])
            ->assertRedirect(route('owner.mcp-clients.index'));
        $rotatedToken = session('issued_token');
        $client = DB::table('mcp_clients')->find($client->id);
        $this->assertNotSame($firstToken, $rotatedToken);
        $this->assertSame(hash('sha256', $rotatedToken), $client->token_hash);
        $this->assertEqualsWithDelta(30, now()->diffInDays($client->expires_at), 1);

        $this->patch(route('owner.mcp-clients.update', $client->id), ['allowed_ips' => '198.51.100.7/32'])
            ->assertRedirect(route('owner.mcp-clients.index'));
        $this->assertSame('198.51.100.7/32', DB::table('mcp_clients')->find($client->id)->allowed_ips);

        $this->delete(route('owner.mcp-clients.destroy', $client->id))
            ->assertRedirect(route('owner.mcp-clients.index'));
        $this->assertNull(DB::table('mcp_clients')->find($client->id));
    }

    public function test_client_creation_rejects_invalid_ips_and_expiries_over_ninety_days(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']));
        $base = ['name' => 'bad-client', 'expires_in_days' => 90];

        $this->from(route('owner.mcp-clients.index'))->post(route('owner.mcp-clients.store'), $base + ['allowed_ips' => '999.1.1.1'])
            ->assertRedirect(route('owner.mcp-clients.index'))->assertSessionHasErrors('allowed_ips');
        $this->from(route('owner.mcp-clients.index'))->post(route('owner.mcp-clients.store'), $base + ['allowed_ips' => '192.0.2.1/33'])
            ->assertRedirect(route('owner.mcp-clients.index'))->assertSessionHasErrors('allowed_ips');
        $this->from(route('owner.mcp-clients.index'))->post(route('owner.mcp-clients.store'), $base + ['allowed_ips' => '2001:db8::/129'])
            ->assertRedirect(route('owner.mcp-clients.index'))->assertSessionHasErrors('allowed_ips');
        $this->from(route('owner.mcp-clients.index'))->post(route('owner.mcp-clients.store'), ['name' => 'long-token', 'expires_in_days' => 91])
            ->assertRedirect(route('owner.mcp-clients.index'))->assertSessionHasErrors('expires_in_days');
        $this->assertSame(0, DB::table('mcp_clients')->count());
    }

    public function test_token_rotation_rejects_expiry_over_ninety_days(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']));
        $id = DB::table('mcp_clients')->insertGetId([
            'name' => 'rotate-limit', 'token_hash' => hash('sha256', 'old-token'), 'active' => true,
            'expires_at' => now()->addDay(), 'created_at' => now(), 'updated_at' => now(),
        ]);
        $oldHash = DB::table('mcp_clients')->find($id)->token_hash;

        $this->from(route('owner.mcp-clients.index'))
            ->post(route('owner.mcp-clients.rotate', $id), ['expires_in_days' => 91])
            ->assertSessionHasErrors('expires_in_days');
        $this->assertSame($oldHash, DB::table('mcp_clients')->find($id)->token_hash);
    }

    public function test_allowlist_update_rejects_invalid_address(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']));
        $id = DB::table('mcp_clients')->insertGetId([
            'name' => 'ip-test', 'token_hash' => hash('sha256', 'token'), 'active' => true,
            'expires_at' => now()->addDay(), 'created_at' => now(), 'updated_at' => now(),
        ]);

        $this->from(route('owner.mcp-clients.index'))
            ->patch(route('owner.mcp-clients.update', $id), ['allowed_ips' => '10.0.0.1/999'])
            ->assertSessionHasErrors('allowed_ips');
    }

    public function test_admin_cannot_manage_mcp_clients(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'admin']))
            ->get(route('owner.mcp-clients.index'))
            ->assertForbidden();
    }

    public function test_client_list_never_renders_stored_token_hash(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']));
        DB::table('mcp_clients')->insert([
            'name' => 'safe-client', 'token_hash' => hash('sha256', 'secret-token'),
            'active' => true, 'allowed_ips' => null, 'expires_at' => now()->addDay(), 'created_at' => now(), 'updated_at' => now(),
        ]);

        $this->get(route('owner.mcp-clients.index'))
            ->assertOk()
            ->assertSee('safe-client')
            ->assertDontSee(hash('sha256', 'secret-token'));
    }
}
